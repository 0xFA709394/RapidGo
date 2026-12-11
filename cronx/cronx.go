// Package cronx 是内置 cron 解析与调度组件：
// 按配置时区调度、任务级 recover、防重入（SkipIfStillRunning）、
// 任务超时与可选分布式锁（多实例部署单节点执行）、结构化日志。
// 支持标准 5 字段表达式、@every/@hourly 等描述符，不依赖第三方 cron 库。
package cronx

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rapidgo/rapidgo/config"
	"github.com/rapidgo/rapidgo/logx"
	"github.com/rapidgo/rapidgo/metrics"
)

// JobFn 任务函数。ctx 在组件停机时取消（或任务超时），长任务应感知退出。
type JobFn func(ctx context.Context) error

// ErrJobLocked 表示任务锁已被其他执行者持有，本次未运行任务。
var ErrJobLocked = errors.New("cronx: job lock held")

// ErrJobNotFound 表示按名称执行的任务不存在。
var ErrJobNotFound = errors.New("cronx: job not found")

// Server 定时任务组件。
type Server struct {
	cfg     config.Cron
	log     *slog.Logger
	jobs    []jobSpec
	c       *cronScheduler
	ctx     context.Context
	running atomic.Bool
	metrics *metrics.Metrics
}

// NewServer 创建组件；任务通过 Add / AddJob 登记后统一在 Start 时调度。
func NewServer(cfg config.Cron, log *slog.Logger) *Server {
	if log == nil {
		log = slog.Default()
	}
	return &Server{cfg: cfg, log: logx.Component(log, "cron")}
}

// Add 登记任务（简写形式）。spec 为标准 5 字段 cron 表达式或 @every/@hourly
// 等描述符；表达式在此处即时校验。
func (s *Server) Add(name, spec string, fn JobFn) error {
	return s.AddJob(Job{Name: name, Spec: spec, Fn: fn})
}

// AddJob 登记任务，支持超时与分布式锁。
func (s *Server) AddJob(j Job) error {
	if j.Name == "" || j.Spec == "" || j.Fn == nil || j.LockRenewInterval < 0 {
		return fmt.Errorf("cronx: invalid job %q", j.Name)
	}
	schedule, err := parseSchedule(j.Spec)
	if err != nil {
		return fmt.Errorf("cronx: invalid spec for %s: %w", j.Name, err)
	}
	for _, existing := range s.jobs {
		if existing.job.Name == j.Name {
			return fmt.Errorf("cronx: duplicate job name %q", j.Name)
		}
	}
	s.jobs = append(s.jobs, jobSpec{job: j, schedule: schedule})
	return nil
}

// WithMetrics 绑定 cron 指标。
func (s *Server) WithMetrics(m *metrics.Metrics) *Server {
	s.metrics = m
	return s
}

// Name 组件名。
func (s *Server) Name() string { return "cron" }

// Start 启动调度器并注册全部任务。
func (s *Server) Start(ctx context.Context) error {
	if s.running.Load() {
		return fmt.Errorf("cronx: already started")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	s.ctx = ctx
	loc := time.Local
	if s.cfg.Timezone != "" {
		l, err := time.LoadLocation(s.cfg.Timezone)
		if err != nil {
			return fmt.Errorf("cronx: load timezone %s: %w", s.cfg.Timezone, err)
		}
		loc = l
	}
	s.c = newScheduler(loc, s.log)
	for i := range s.jobs {
		j := s.jobs[i].job
		id := 0
		id = s.c.add(s.jobs[i].schedule, func() { s.runScheduled(id, j) })
		s.jobs[i].entryID = id
		s.log.Info("job registered", "job", j.Name, "spec", j.Spec,
			"timeout", j.Timeout.String(), "locker", j.Locker != nil)
	}
	s.c.start()
	s.running.Store(true)
	s.recordNextRuns()
	return nil
}

func (s *Server) runScheduled(id int, j Job) {
	if !s.c.tryStart(id) {
		s.log.Info("job skipped: previous run still active", "job", j.Name)
		return
	}
	defer s.c.finish(id)
	defer func() { s.metrics.SetCronNextRun(j.Name, s.c.next(id)) }()
	_ = s.runJob(s.ctx, j)
}

func (s *Server) recordNextRuns() {
	if s.metrics == nil {
		return
	}
	for _, js := range s.jobs {
		if js.entryID != 0 {
			s.metrics.SetCronNextRun(js.job.Name, s.c.next(js.entryID))
		}
	}
}

// Run 按名称同步执行任务，复用任务超时和分布式锁，不改变原有调度计划。
// 任务尚未启动调度器时也可调用；返回任务错误、锁错误或 panic 转换后的错误。
func (s *Server) Run(ctx context.Context, name string) error {
	for _, js := range s.jobs {
		if js.job.Name == name {
			return s.runJob(ctx, js.job)
		}
	}
	return fmt.Errorf("%w: %q", ErrJobNotFound, name)
}

// runJob 包装任务执行：分布式锁 -> 超时 ctx -> 记录耗时。
func (s *Server) runJob(ctx context.Context, j Job) (err error) {
	start := time.Now()
	jlog := s.log.With("job", j.Name)
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("cronx: job %s panic: %v", j.Name, recovered)
			jlog.Error("job failed", "err", err, "cost_ms", time.Since(start).Milliseconds())
		}
		result := "ok"
		if errors.Is(err, ErrJobLocked) {
			result = "skipped"
		} else if err != nil {
			result = "error"
		}
		s.metrics.RecordCronResult(j.Name, time.Since(start), result)
	}()

	if j.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, j.Timeout)
		defer cancel()
	}

	if j.Locker != nil {
		// 锁 TTL 取任务超时的 2 倍（下限 1 分钟），保证覆盖执行期
		ttl := 2 * j.Timeout
		if ttl < time.Minute {
			ttl = time.Minute
		}
		release, ok, lockErr := j.Locker.Acquire(ctx, j.Name, ttl)
		if lockErr != nil {
			jlog.Error("acquire lock failed", "err", lockErr)
			return fmt.Errorf("cronx: acquire lock for %s: %w", j.Name, lockErr)
		}
		if !ok {
			jlog.Info("job skipped: lock held by another node")
			return ErrJobLocked
		}
		defer release()
		if renewing, ok := j.Locker.(RenewingLocker); ok {
			jobCtx, cancel := context.WithCancel(ctx)
			ctx = jobCtx
			var renewWG sync.WaitGroup
			renewWG.Add(1)
			go func() {
				defer renewWG.Done()
				s.renewLock(jobCtx, cancel, renewing, j, ttl)
			}()
			defer func() {
				cancel()
				renewWG.Wait()
			}()
		}
	}

	jlog.Info("job start")
	if err := j.Fn(ctx); err != nil {
		if ctx.Err() != nil {
			jlog.Warn("job interrupted", "cost_ms", time.Since(start).Milliseconds(), "reason", ctx.Err())
			return err
		}
		jlog.Error("job failed", "err", err, "cost_ms", time.Since(start).Milliseconds())
		return err
	}
	jlog.Info("job done", "cost_ms", time.Since(start).Milliseconds())
	return nil
}

func (s *Server) renewLock(ctx context.Context, cancel context.CancelFunc, locker RenewingLocker, j Job, ttl time.Duration) {
	interval := j.LockRenewInterval
	if interval <= 0 {
		interval = ttl / 3
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			renewCtx, renewCancel := context.WithTimeout(ctx, interval)
			err := locker.Renew(renewCtx, j.Name, ttl)
			renewCancel()
			if err != nil {
				s.log.Error("renew lock failed; cancelling job", "job", j.Name, "err", err)
				cancel()
				return
			}
		}
	}
}

// Stop 停止调度并等待正在执行的任务结束（受 ctx 超时约束）。
func (s *Server) Stop(ctx context.Context) error {
	s.running.Store(false)
	if s.c == nil {
		return nil
	}
	if err := s.c.stopAndWait(ctx); err != nil {
		return fmt.Errorf("cronx: stop timed out with running jobs")
	}
	return nil
}
