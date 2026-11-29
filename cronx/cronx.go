// Package cronx 基于 robfig/cron v3 的定时任务组件：
// 按配置时区调度、任务级 recover、防重入（SkipIfStillRunning）、
// 任务超时与可选分布式锁（多实例部署单节点执行）、结构化日志。
package cronx

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/robfig/cron/v3"

	"github.com/rapidgo/rapidgo/config"
	"github.com/rapidgo/rapidgo/logx"
)

// JobFn 任务函数。ctx 在组件停机时取消（或任务超时），长任务应感知退出。
type JobFn func(ctx context.Context) error

// Server 定时任务组件。
type Server struct {
	cfg  config.Cron
	log  *slog.Logger
	jobs []jobSpec
	c    *cron.Cron
	ctx  context.Context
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
	if j.Name == "" || j.Spec == "" || j.Fn == nil {
		return fmt.Errorf("cronx: invalid job %q", j.Name)
	}
	if _, err := cron.ParseStandard(j.Spec); err != nil {
		return fmt.Errorf("cronx: invalid spec for %s: %w", j.Name, err)
	}
	s.jobs = append(s.jobs, jobSpec{job: j})
	return nil
}

// Name 组件名。
func (s *Server) Name() string { return "cron" }

// Start 启动调度器并注册全部任务。
func (s *Server) Start(ctx context.Context) error {
	s.ctx = ctx
	loc := time.Local
	if s.cfg.Timezone != "" {
		l, err := time.LoadLocation(s.cfg.Timezone)
		if err != nil {
			return fmt.Errorf("cronx: load timezone %s: %w", s.cfg.Timezone, err)
		}
		loc = l
	}
	s.c = cron.New(
		cron.WithLocation(loc),
		cron.WithChain(
			cron.Recover(cron.PrintfLogger(slogWriter{s.log})),
			cron.SkipIfStillRunning(cron.PrintfLogger(slogWriter{s.log})),
		),
	)
	for _, js := range s.jobs {
		j := js.job
		if _, err := s.c.AddFunc(j.Spec, func() { s.runJob(j) }); err != nil {
			return fmt.Errorf("cronx: add job %s (%s): %w", j.Name, j.Spec, err)
		}
		s.log.Info("job registered", "job", j.Name, "spec", j.Spec,
			"timeout", j.Timeout.String(), "locker", j.Locker != nil)
	}
	s.c.Start()
	return nil
}

// runJob 包装任务执行：分布式锁 -> 超时 ctx -> 记录耗时。
func (s *Server) runJob(j Job) {
	start := time.Now()
	jlog := s.log.With("job", j.Name)

	ctx := s.ctx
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
		release, ok, err := j.Locker.Acquire(ctx, j.Name, ttl)
		if err != nil {
			jlog.Error("acquire lock failed", "err", err)
			return
		}
		if !ok {
			jlog.Info("job skipped: lock held by another node")
			return
		}
		defer release()
	}

	jlog.Info("job start")
	if err := j.Fn(ctx); err != nil {
		if ctx.Err() != nil {
			jlog.Warn("job interrupted", "cost_ms", time.Since(start).Milliseconds(), "reason", ctx.Err())
			return
		}
		jlog.Error("job failed", "err", err, "cost_ms", time.Since(start).Milliseconds())
		return
	}
	jlog.Info("job done", "cost_ms", time.Since(start).Milliseconds())
}

// Stop 停止调度并等待正在执行的任务结束（受 ctx 超时约束）。
func (s *Server) Stop(ctx context.Context) error {
	if s.c == nil {
		return nil
	}
	stopCtx := s.c.Stop()
	select {
	case <-stopCtx.Done():
		return nil
	case <-ctx.Done():
		return fmt.Errorf("cronx: stop timed out with running jobs")
	}
}

// slogWriter 适配 slog 给 cron 内置日志。
type slogWriter struct{ l *slog.Logger }

func (w slogWriter) Printf(format string, args ...any) {
	w.l.Info(fmt.Sprintf(format, args...))
}
