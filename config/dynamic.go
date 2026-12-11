package config

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Subscriber 在配置重载成功后收到新配置。回调不应长期阻塞，也不应修改配置。
type Subscriber func(*Config)

// DynamicOption 配置 Dynamic。
type DynamicOption func(*Dynamic)

// WithDynamicInterval 设置文件检查间隔，默认 30s。
func WithDynamicInterval(interval time.Duration) DynamicOption {
	return func(d *Dynamic) {
		if interval > 0 {
			d.interval = interval
		}
	}
}

// WithDynamicLogger 设置热加载日志 logger。
func WithDynamicLogger(log *slog.Logger) DynamicOption {
	return func(d *Dynamic) {
		if log != nil {
			d.log = log
		}
	}
}

// WithDynamicLogLevel 绑定 slog.LevelVar，重载成功后自动更新日志级别。
func WithDynamicLogLevel(level *slog.LevelVar) DynamicOption {
	return func(d *Dynamic) { d.level = level }
}

// Dynamic 是支持文件热重载的统一配置容器。
//
// 它实现 rapidgo.Component 所需的 Name/Start/Stop，可直接注册到 App。注意：
// 只有主动调用 Get 或订阅回调的代码会感知变化；HTTP 监听地址、数据库连接等
// 启动期组件不会自动重建，动态配置适合日志级别、限流阈值等运行期参数。
type Dynamic struct {
	path     string
	interval time.Duration
	log      *slog.Logger
	level    *slog.LevelVar

	current atomic.Pointer[Config]

	mu          sync.Mutex
	subscribers []Subscriber
	started     bool
	stop        chan struct{}
	done        chan struct{}
	lastMod     time.Time
	lastSize    int64
}

// NewDynamic 创建并首次加载动态配置。文件非法或生产环境严格校验失败时返回错误。
func NewDynamic(path string, opts ...DynamicOption) (*Dynamic, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, fmt.Errorf("config: dynamic config path required")
	}
	d := &Dynamic{
		path:     path,
		interval: 30 * time.Second,
		log:      slog.Default(),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(d)
		}
	}
	cfg, info, err := d.load()
	if err != nil {
		return nil, err
	}
	d.current.Store(cfg)
	d.applyLevel(cfg)
	d.lastMod = info.ModTime()
	d.lastSize = info.Size()
	return d, nil
}

// Name 组件名。
func (d *Dynamic) Name() string { return "config" }

// Path 返回配置文件路径。
func (d *Dynamic) Path() string { return d.path }

// Get 返回当前配置快照。调用方必须把返回的配置视为只读。
func (d *Dynamic) Get() *Config { return d.current.Load() }

// Subscribe 注册重载回调；返回的函数可取消订阅。
func (d *Dynamic) Subscribe(fn Subscriber) (cancel func()) {
	if fn == nil {
		return func() {}
	}
	d.mu.Lock()
	index := len(d.subscribers)
	d.subscribers = append(d.subscribers, fn)
	d.mu.Unlock()
	return func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		if index < len(d.subscribers) {
			d.subscribers[index] = nil
		}
	}
}

// Start 加载最新配置并开始轮询文件变化。
func (d *Dynamic) Start(ctx context.Context) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	d.mu.Lock()
	if d.started {
		d.mu.Unlock()
		return fmt.Errorf("config: dynamic config already started")
	}
	cfg, info, err := d.load()
	if err != nil {
		d.mu.Unlock()
		return err
	}
	d.current.Store(cfg)
	d.applyLevel(cfg)
	d.lastMod = info.ModTime()
	d.lastSize = info.Size()
	stop := make(chan struct{})
	done := make(chan struct{})
	d.stop = stop
	d.done = done
	d.started = true
	go d.loop(stop, done)
	d.mu.Unlock()
	d.notify(cfg)
	return nil
}

// Stop 停止轮询；重复调用返回 nil。
func (d *Dynamic) Stop(ctx context.Context) error {
	d.mu.Lock()
	if !d.started {
		d.mu.Unlock()
		return nil
	}
	stop, done := d.stop, d.done
	d.started = false
	d.mu.Unlock()
	close(stop)
	if ctx == nil {
		<-done
		return nil
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Reload 立即重新加载配置。失败时保留旧配置并返回错误。
func (d *Dynamic) Reload() error {
	cfg, info, err := d.load()
	if err != nil {
		return err
	}
	d.current.Store(cfg)
	d.applyLevel(cfg)
	d.mu.Lock()
	d.lastMod = info.ModTime()
	d.lastSize = info.Size()
	d.mu.Unlock()
	d.notify(cfg)
	d.log.Info("configuration reloaded", "path", d.path, "env", cfg.App.Env)
	return nil
}

func (d *Dynamic) load() (*Config, os.FileInfo, error) {
	info, err := os.Stat(d.path)
	if err != nil {
		return nil, nil, fmt.Errorf("config: stat %s: %w", d.path, err)
	}
	cfg, err := Load(d.path)
	if err != nil {
		return nil, nil, err
	}
	if err := cfg.Validate(cfg.App.Env == "prod"); err != nil {
		return nil, nil, err
	}
	return cfg, info, nil
}

func (d *Dynamic) applyLevel(cfg *Config) {
	if d.level == nil || cfg == nil {
		return
	}
	switch strings.ToLower(cfg.Log.Level) {
	case "debug":
		d.level.Set(slog.LevelDebug)
	case "warn", "warning":
		d.level.Set(slog.LevelWarn)
	case "error":
		d.level.Set(slog.LevelError)
	default:
		d.level.Set(slog.LevelInfo)
	}
}

func (d *Dynamic) loop(stop, done chan struct{}) {
	defer close(done)
	ticker := time.NewTicker(d.interval)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			d.reloadIfChanged()
		}
	}
}

func (d *Dynamic) reloadIfChanged() {
	info, err := os.Stat(d.path)
	if err != nil {
		d.log.Warn("config reload skipped", "path", d.path, "err", err)
		return
	}
	d.mu.Lock()
	unchanged := info.ModTime().Equal(d.lastMod) && info.Size() == d.lastSize
	d.mu.Unlock()
	if unchanged {
		return
	}
	if err := d.Reload(); err != nil {
		d.log.Warn("config reload failed", "path", d.path, "err", err)
	}
}

func (d *Dynamic) notify(cfg *Config) {
	d.mu.Lock()
	subscribers := append([]Subscriber(nil), d.subscribers...)
	d.mu.Unlock()
	for _, fn := range subscribers {
		if fn == nil {
			continue
		}
		func() {
			defer func() {
				if recovered := recover(); recovered != nil {
					d.log.Error("config subscriber panic", "panic", recovered)
				}
			}()
			fn(cfg)
		}()
	}
}
