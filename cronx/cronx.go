// Package cronx 基于 robfig/cron v3 的定时任务组件：
// 按配置时区调度、任务级 recover、防重入（SkipIfStillRunning）、结构化日志。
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

// JobFn 任务函数。ctx 在组件停机时取消，长任务应感知退出。
type JobFn func(ctx context.Context) error

// Server 定时任务组件。
type Server struct {
	cfg  config.Cron
	log  *slog.Logger
	jobs []jobSpec
	c    *cron.Cron
	ctx  context.Context
}

type jobSpec struct {
	name string
	spec string
	fn   JobFn
}

// NewServer 创建组件；任务通过 Add 登记后统一在 Start 时调度。
func NewServer(cfg config.Cron, log *slog.Logger) *Server {
	if log == nil {
		log = slog.Default()
	}
	return &Server{cfg: cfg, log: logx.Component(log, "cron")}
}

// Add 登记任务。spec 为标准 5 字段 cron 表达式或 @every/@hourly 等描述符；
// 表达式在此处即时校验。
func (s *Server) Add(name, spec string, fn JobFn) error {
	if name == "" || spec == "" || fn == nil {
		return fmt.Errorf("cronx: invalid job %q", name)
	}
	if _, err := cron.ParseStandard(spec); err != nil {
		return fmt.Errorf("cronx: invalid spec for %s: %w", name, err)
	}
	s.jobs = append(s.jobs, jobSpec{name: name, spec: spec, fn: fn})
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
	for _, j := range s.jobs {
		fn := j
		if _, err := s.c.AddFunc(j.spec, func() { s.runJob(fn) }); err != nil {
			return fmt.Errorf("cronx: add job %s (%s): %w", j.name, j.spec, err)
		}
		s.log.Info("job registered", "job", j.name, "spec", j.spec)
	}
	s.c.Start()
	return nil
}

// runJob 包装任务执行：注入 ctx、记录耗时。
func (s *Server) runJob(j jobSpec) {
	start := time.Now()
	jlog := s.log.With("job", j.name)
	jlog.Info("job start")
	if err := j.fn(s.ctx); err != nil {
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
