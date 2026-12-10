// Package rapidgo 是框架核心：统一的 App 生命周期，用于在单个进程中
// 托管多种服务组件（HTTP、gRPC、cron、WebSocket/IM、MQ 消费者等）。
//
// 组件按注册顺序 Start，按相反顺序 Stop；收到退出信号（SIGINT/SIGTERM）
// 或外部 ctx 取消后执行优雅停机。
package rapidgo

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os/signal"
	"syscall"
	"time"

	"github.com/rapidgo/rapidgo/config"
	"github.com/rapidgo/rapidgo/logx"
)

// Component 是所有可被 App 托管组件的抽象。
// Start 应完成监听/连接等初始化后立即返回（后台工作用 goroutine 承载），
// ctx 在 App 停机时被取消，可用于感知退出。
type Component interface {
	Name() string
	Start(ctx context.Context) error
	Stop(ctx context.Context) error
}

// App 服务端应用实例。
type App struct {
	cfg         *config.Config
	log         *slog.Logger
	comps       []Component
	started     []Component
	stopTimeout time.Duration
}

type Option func(*App) error

// Version 框架版本号（发布时更新；可用 ldflags 注入 GitCommit）。
const Version = "0.2.0"

// GitCommit 构建时通过 -ldflags 注入。
var GitCommit string

// New 创建 App。WithConfig/WithConfigFile 之外的组件需通过 Register 注册。
// 生产环境（app.env=prod）自动执行严格配置校验，安全项缺失时启动失败。
func New(opts ...Option) (*App, error) {
	a := &App{
		cfg:         config.Default(),
		stopTimeout: 10 * time.Second,
	}
	for _, o := range opts {
		if err := o(a); err != nil {
			return nil, err
		}
	}
	if err := a.cfg.Validate(a.cfg.App.Env == "prod"); err != nil {
		return nil, err
	}
	if a.log == nil {
		a.log = logx.New(logx.Options{
			Level:      a.cfg.Log.Level,
			Format:     a.cfg.Log.Format,
			Output:     a.cfg.Log.Output,
			MaxSizeMB:  a.cfg.Log.MaxSizeMB,
			MaxBackups: a.cfg.Log.MaxBackups,
			MaxAgeDays: a.cfg.Log.MaxAgeDays,
			Compress:   a.cfg.Log.Compress,
		})
	}
	return a, nil
}

// WithConfig 直接注入配置。
func WithConfig(cfg *config.Config) Option {
	return func(a *App) error {
		if cfg == nil {
			return fmt.Errorf("rapidgo: nil config")
		}
		a.cfg = cfg
		return nil
	}
}

// WithConfigFile 从 YAML 文件加载配置（叠加环境变量）。
func WithConfigFile(path string) Option {
	return func(a *App) error {
		cfg, err := config.Load(path)
		if err != nil {
			return err
		}
		a.cfg = cfg
		return nil
	}
}

// WithLogger 注入自定义根 logger（默认按 config.Log 创建）。
func WithLogger(l *slog.Logger) Option {
	return func(a *App) error {
		if l == nil {
			return fmt.Errorf("rapidgo: nil logger")
		}
		a.log = l
		return nil
	}
}

// WithShutdownTimeout 设置停机超时（默认 10s）。
func WithShutdownTimeout(d time.Duration) Option {
	return func(a *App) error {
		if d <= 0 {
			return fmt.Errorf("rapidgo: shutdown timeout must be positive")
		}
		a.stopTimeout = d
		return nil
	}
}

// Register 注册组件（启动顺序即注册顺序）。重复的组件名会记录告警
// （同名不影响运行，但通常意味着装配笔误）。
func (a *App) Register(comps ...Component) {
	for _, c := range comps {
		if c == nil {
			continue
		}
		if a.log != nil {
			for _, existing := range a.comps {
				if existing.Name() == c.Name() {
					a.log.Warn("duplicate component name", "name", c.Name())
					break
				}
			}
		}
		a.comps = append(a.comps, c)
	}
}

// Config 返回应用配置。
func (a *App) Config() *config.Config { return a.cfg }

// Logger 返回根 logger。
func (a *App) Logger() *slog.Logger { return a.log }

// Run 启动全部组件并阻塞，直到 ctx 取消或收到 SIGINT/SIGTERM，随后优雅停机。
// 任一组件启动失败时，回滚已启动组件并返回错误。
func (a *App) Run(ctx context.Context) error {
	// 外部 ctx 与退出信号合并。
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	sigCtx, sigStop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer sigStop()

	for _, c := range a.comps {
		clog := logx.Component(a.log, c.Name())
		clog.Info("starting")
		if err := c.Start(ctx); err != nil {
			startErr := fmt.Errorf("rapidgo: component %s start: %w", c.Name(), err)
			shutdownErr := a.Shutdown(context.Background())
			if shutdownErr != nil {
				return errors.Join(startErr, shutdownErr)
			}
			return startErr
		}
		a.started = append(a.started, c)
	}

	names := make([]string, 0, len(a.started))
	for _, c := range a.started {
		names = append(names, c.Name())
	}
	a.log.Info("app started",
		"name", a.cfg.App.Name,
		"env", a.cfg.App.Env,
		"version", Version,
		"commit", GitCommit,
		"components", fmt.Sprintf("%v", names),
	)

	<-sigCtx.Done()
	a.log.Info("shutdown signal received")
	return a.Shutdown(context.Background())
}

// Shutdown 按注册的相反顺序停止全部组件，并汇总带组件名的停止错误。
func (a *App) Shutdown(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, a.stopTimeout)
	defer cancel()

	var shutdownErrors []error
	for i := len(a.started) - 1; i >= 0; i-- {
		c := a.started[i]
		clog := logx.Component(a.log, c.Name())
		clog.Info("stopping")
		if err := c.Stop(ctx); err != nil {
			clog.Error("stop failed", "err", err)
			shutdownErrors = append(shutdownErrors, fmt.Errorf("component %s: %w", c.Name(), err))
		}
	}
	a.started = nil
	if len(shutdownErrors) > 0 {
		return fmt.Errorf("rapidgo: shutdown: %w", errors.Join(shutdownErrors...))
	}
	a.log.Info("app stopped")
	return nil
}
