package config

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// RemoteOption 配置 Remote。
type RemoteOption func(*Remote)

// WithRemoteInterval 设置轮询间隔，默认 30s。
func WithRemoteInterval(interval time.Duration) RemoteOption {
	return func(r *Remote) {
		if interval > 0 {
			r.interval = interval
		}
	}
}

// WithRemoteLogger 设置日志 logger。
func WithRemoteLogger(log *slog.Logger) RemoteOption {
	return func(r *Remote) {
		if log != nil {
			r.log = log
		}
	}
}

// WithRemoteLogLevel 绑定 slog.LevelVar，配置变化后自动更新日志级别。
func WithRemoteLogLevel(level *slog.LevelVar) RemoteOption {
	return func(r *Remote) { r.level = level }
}

// WithRemoteHeaders 设置请求头（如 Authorization）。
func WithRemoteHeaders(headers map[string]string) RemoteOption {
	return func(r *Remote) {
		for key, value := range headers {
			r.headers.Set(key, value)
		}
	}
}

// WithRemoteHTTPClient 设置 HTTP 客户端（含 TLS/代理/超时）。
func WithRemoteHTTPClient(client *http.Client) RemoteOption {
	return func(r *Remote) {
		if client != nil {
			r.client = client
		}
	}
}

// WithRemoteTimeout 设置请求超时，默认 10s。
func WithRemoteTimeout(timeout time.Duration) RemoteOption {
	return func(r *Remote) {
		if timeout > 0 {
			r.timeout = timeout
		}
	}
}

// WithRemoteMaxBodyBytes 设置响应体上限，默认 10 MiB。
func WithRemoteMaxBodyBytes(limit int64) RemoteOption {
	return func(r *Remote) {
		if limit > 0 {
			r.maxBody = limit
		}
	}
}

// Remote 从 HTTP(S) 配置端点轮询 YAML/JSON 配置，支持 ETag/Last-Modified
// 条件请求、严格校验、原子替换与订阅回调。适用于 Apollo/Nacos 网关或
// 自建配置服务。它实现 rapidgo.Component。
type Remote struct {
	url      string
	interval time.Duration
	timeout  time.Duration
	maxBody  int64
	client   *http.Client
	headers  http.Header
	log      *slog.Logger
	level    *slog.LevelVar

	current atomic.Pointer[Config]

	etagMu       sync.Mutex
	etag         string
	lastModified string

	mu          sync.Mutex
	subscribers []Subscriber
	started     bool
	stop        chan struct{}
	done        chan struct{}
}

// NewRemote 创建远程配置并立即拉取一次；失败返回错误。
func NewRemote(endpoint string, opts ...RemoteOption) (*Remote, error) {
	endpoint = strings.TrimSpace(endpoint)
	parsed, err := url.Parse(endpoint)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return nil, fmt.Errorf("config: invalid remote endpoint %q", endpoint)
	}
	r := &Remote{
		url:      endpoint,
		interval: 30 * time.Second,
		timeout:  10 * time.Second,
		maxBody:  10 << 20,
		headers:  http.Header{},
		log:      slog.Default(),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(r)
		}
	}
	if r.client == nil {
		r.client = &http.Client{Timeout: r.timeout}
	}
	cfg, _, err := r.fetch(context.Background(), false)
	if err != nil {
		return nil, err
	}
	r.current.Store(cfg)
	r.applyLevel(cfg)
	return r, nil
}

// Name 组件名。
func (r *Remote) Name() string { return "config-remote" }

// URL 返回配置端点。
func (r *Remote) URL() string { return r.url }

// Get 返回当前配置快照；调用方必须视为只读。
func (r *Remote) Get() *Config { return r.current.Load() }

// Subscribe 注册重载回调；返回函数取消订阅。
func (r *Remote) Subscribe(fn Subscriber) (cancel func()) {
	if fn == nil {
		return func() {}
	}
	r.mu.Lock()
	index := len(r.subscribers)
	r.subscribers = append(r.subscribers, fn)
	r.mu.Unlock()
	return func() {
		r.mu.Lock()
		if index < len(r.subscribers) {
			r.subscribers[index] = nil
		}
		r.mu.Unlock()
	}
}

// Start 拉取最新配置并启动轮询。
func (r *Remote) Start(ctx context.Context) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	r.mu.Lock()
	if r.started {
		r.mu.Unlock()
		return fmt.Errorf("config: remote config already started")
	}
	r.mu.Unlock()
	cfg, _, err := r.fetch(ctx, false)
	if err != nil {
		return err
	}
	r.current.Store(cfg)
	r.applyLevel(cfg)
	r.mu.Lock()
	if r.started {
		r.mu.Unlock()
		return fmt.Errorf("config: remote config already started")
	}
	stop := make(chan struct{})
	done := make(chan struct{})
	r.stop = stop
	r.done = done
	r.started = true
	go r.loop(stop, done)
	r.mu.Unlock()
	r.notify(cfg)
	return nil
}

// Stop 停止轮询；重复调用返回 nil。
func (r *Remote) Stop(ctx context.Context) error {
	r.mu.Lock()
	if !r.started {
		r.mu.Unlock()
		return nil
	}
	stop, done := r.stop, r.done
	r.started = false
	r.mu.Unlock()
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

// Reload 立即拉取配置；304 或失败时保留旧配置。
func (r *Remote) Reload() error {
	cfg, changed, err := r.fetch(context.Background(), true)
	if err != nil {
		return err
	}
	if !changed || cfg == nil {
		return nil
	}
	r.current.Store(cfg)
	r.applyLevel(cfg)
	r.notify(cfg)
	r.log.Info("remote configuration reloaded", "url", r.url, "env", cfg.App.Env)
	return nil
}

func (r *Remote) loop(stop, done chan struct{}) {
	defer close(done)
	ticker := time.NewTicker(r.interval)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			cfg, changed, err := r.fetch(context.Background(), true)
			if err != nil {
				r.log.Warn("remote configuration reload failed", "url", r.url, "err", err)
				continue
			}
			if !changed || cfg == nil {
				continue
			}
			r.current.Store(cfg)
			r.applyLevel(cfg)
			r.notify(cfg)
			r.log.Info("remote configuration reloaded", "url", r.url, "env", cfg.App.Env)
		}
	}
}

func (r *Remote) fetch(ctx context.Context, conditional bool) (*Config, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	requestCtx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(requestCtx, http.MethodGet, r.url, nil)
	if err != nil {
		return nil, false, fmt.Errorf("config: build remote request: %w", err)
	}
	for key, values := range r.headers {
		for _, value := range values {
			req.Header.Add(key, value)
		}
	}
	if conditional {
		r.etagMu.Lock()
		etag, lastModified := r.etag, r.lastModified
		r.etagMu.Unlock()
		if etag != "" {
			req.Header.Set("If-None-Match", etag)
		}
		if lastModified != "" {
			req.Header.Set("If-Modified-Since", lastModified)
		}
	}
	resp, err := r.client.Do(req)
	if err != nil {
		return nil, false, fmt.Errorf("config: fetch %s: %w", r.url, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotModified {
		return nil, false, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, false, fmt.Errorf("config: remote status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, r.maxBody+1))
	if err != nil {
		return nil, false, fmt.Errorf("config: read remote config: %w", err)
	}
	if int64(len(data)) > r.maxBody {
		return nil, false, fmt.Errorf("config: remote config exceeds %d bytes", r.maxBody)
	}
	cfg, err := Parse(data)
	if err != nil {
		return nil, false, err
	}
	if err := cfg.Validate(cfg.App.Env == "prod"); err != nil {
		return nil, false, err
	}
	r.etagMu.Lock()
	r.etag = resp.Header.Get("ETag")
	r.lastModified = resp.Header.Get("Last-Modified")
	r.etagMu.Unlock()
	return cfg, true, nil
}

func (r *Remote) notify(cfg *Config) {
	r.mu.Lock()
	subscribers := make([]Subscriber, 0, len(r.subscribers))
	for _, fn := range r.subscribers {
		if fn != nil {
			subscribers = append(subscribers, fn)
		}
	}
	r.mu.Unlock()
	for _, fn := range subscribers {
		fn(cfg)
	}
}

func (r *Remote) applyLevel(cfg *Config) {
	if r.level == nil || cfg == nil {
		return
	}
	switch strings.ToLower(cfg.Log.Level) {
	case "debug":
		r.level.Set(slog.LevelDebug)
	case "warn", "warning":
		r.level.Set(slog.LevelWarn)
	case "error":
		r.level.Set(slog.LevelError)
	default:
		r.level.Set(slog.LevelInfo)
	}
}
