package httpx

import (
	"context"
	"crypto/tls"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/rapidgo/rapidgo/config"
	"github.com/rapidgo/rapidgo/health"
	"github.com/rapidgo/rapidgo/internal/netlimit"
	"github.com/rapidgo/rapidgo/internal/tlsutil"
	"github.com/rapidgo/rapidgo/logx"
	"github.com/rapidgo/rapidgo/metrics"
)

// Server 实现 rapidgo.Component 的 HTTP 服务组件。
// Start 同步完成端口监听（地址冲突立即报错），Serve 在后台 goroutine 承载。
type Server struct {
	cfg              config.HTTP
	log              *slog.Logger
	router           *Router
	srv              *http.Server
	lis              net.Listener
	lisMu            sync.Mutex
	metricsConfig    bool
	metricsHandler   http.Handler
	metrics          *metrics.Metrics
	healthRegistry   *health.Registry
	externalListener net.Listener
	serveErrCh       chan error
	serveDone        chan struct{}
}

// NewServer 创建 HTTP 服务组件；路由通过 s.Router() 注册后再 Start。
func NewServer(cfg config.HTTP, log *slog.Logger) *Server {
	if log == nil {
		log = slog.Default()
	}
	s := &Server{
		cfg:        cfg,
		log:        logx.Component(log, "http"),
		router:     NewRouter(),
		serveErrCh: make(chan error, 1),
	}
	s.router.SetLogger(log)
	return s
}

// WithMetrics 绑定服务指标（TLS 证书过期等）。
func (s *Server) WithMetrics(m *metrics.Metrics) *Server {
	s.metrics = m
	return s
}

// WithMetricsEndpoint 启用 /metrics 端点并指定处理器（一般传 metrics.Metrics.Handler()）。
func (s *Server) WithMetricsEndpoint(h http.Handler) *Server {
	s.metricsConfig = true
	s.metricsHandler = h
	return s
}

// WithHealthRegistry 关联 readiness 注册中心：Start 成功后就绪，Stop 开始时摘流。
// 调用方仍需将 reg.ReadyHandler() 和 reg.LiveHandler() 挂载到所需探针路径。
func (s *Server) WithHealthRegistry(reg *health.Registry) *Server {
	s.healthRegistry = reg
	return s
}

// WithListener 指定已创建的监听器（测试、Unix socket、继承 FD 等场景）。
// 未设置时 Start 使用 cfg.Addr 创建 TCP 监听。
func (s *Server) WithListener(lis net.Listener) *Server {
	s.externalListener = lis
	return s
}

// Errors 返回异步 Serve 错误（缓冲 1，仅首个非正常关闭错误）。
func (s *Server) Errors() <-chan error { return s.serveErrCh }

// Done 在 Serve goroutine 退出后关闭，可用于等待端口真正停止。
func (s *Server) Done() <-chan struct{} { return s.serveDone }

// Router 返回路由器，供业务注册路由。
func (s *Server) Router() *Router { return s.router }

// Name 组件名。
func (s *Server) Name() string { return "http" }

// Start 同步监听端口（fail fast）并开始服务；立即返回，阻塞部分由 goroutine 承载。
func (s *Server) Start(ctx context.Context) error {
	if s.metricsConfig && s.cfg.MetricsEnabled && s.metricsHandler != nil {
		s.router.HandleRaw(http.MethodGet, "/metrics", s.metricsHandler)
	}
	tlsConfig, err := s.buildTLSConfig()
	if err != nil {
		return err
	}
	lis := s.externalListener
	if lis == nil {
		lis, err = net.Listen("tcp", s.cfg.Addr)
		if err != nil {
			return fmt.Errorf("httpx: listen %s: %w", s.cfg.Addr, err)
		}
	}
	if s.cfg.MaxConns > 0 {
		lis = netlimit.Limit(lis, s.cfg.MaxConns)
	}
	s.lisMu.Lock()
	s.lis = lis
	s.lisMu.Unlock()

	readHeaderTimeout := s.cfg.ReadHeaderTimeout
	if readHeaderTimeout <= 0 {
		readHeaderTimeout = 10 * time.Second
	}
	maxHeaderBytes := s.cfg.MaxHeaderBytes
	if maxHeaderBytes <= 0 {
		maxHeaderBytes = 1 << 20
	}
	handler := http.Handler(s.router)
	if s.cfg.MaxBodyBytes > 0 {
		handler = BodyLimit(s.cfg.MaxBodyBytes)(handler)
	}
	if s.cfg.MaxInflight > 0 {
		handler = InflightLimit(s.cfg.MaxInflight)(handler)
	}
	s.srv = &http.Server{
		Addr:              s.cfg.Addr,
		Handler:           handler,
		ReadTimeout:       s.cfg.ReadTimeout,
		WriteTimeout:      s.cfg.WriteTimeout,
		IdleTimeout:       s.cfg.IdleTimeout,
		ReadHeaderTimeout: readHeaderTimeout,
		MaxHeaderBytes:    maxHeaderBytes,
		TLSConfig:         tlsConfig,
		BaseContext:       func(net.Listener) context.Context { return ctx },
	}

	s.serveDone = make(chan struct{})
	// 监听器已就绪，先标记 ready；Serve 若立即失败会在 goroutine 中降级。
	if s.healthRegistry != nil {
		s.healthRegistry.SetReady(true)
	}
	s.log.Info("listening", "addr", lis.Addr().String(), "tls", tlsConfig != nil)
	go func() {
		defer close(s.serveDone)
		var serveErr error
		if tlsConfig != nil {
			serveErr = s.srv.ServeTLS(lis, "", "")
		} else {
			serveErr = s.srv.Serve(lis)
		}
		if serveErr != nil && serveErr != http.ErrServerClosed {
			s.reportServeError(serveErr)
		}
	}()
	return nil
}

func (s *Server) tlsEnabled() bool {
	return s.cfg.TLS.CertFile != "" && s.cfg.TLS.KeyFile != ""
}

// buildTLSConfig 在监听前同步加载证书，避免 ServeTLS 异步失败导致端口已开但不可用。
func (s *Server) buildTLSConfig() (*tls.Config, error) {
	if !s.tlsEnabled() {
		if s.cfg.TLS.CertFile != "" || s.cfg.TLS.KeyFile != "" {
			return nil, fmt.Errorf("httpx: tls.cert_file 与 tls.key_file 必须同时配置")
		}
		return nil, nil
	}
	minVersion := uint16(tls.VersionTLS12)
	switch s.cfg.TLS.MinVersion {
	case "", "1.2":
	case "1.3":
		minVersion = tls.VersionTLS13
	default:
		return nil, fmt.Errorf("httpx: unsupported tls.min_version %q", s.cfg.TLS.MinVersion)
	}
	reloader, err := tlsutil.New(s.cfg.TLS.CertFile, s.cfg.TLS.KeyFile, minVersion)
	if err != nil {
		return nil, fmt.Errorf("httpx: load tls certificate: %w", err)
	}
	reloader.SetReloadObserver(func(notAfter time.Time) { s.metrics.SetTLSExpiry("http", notAfter) })
	tlsConfig := reloader.TLSConfig()
	if s.cfg.TLS.ClientCAFile != "" {
		caReloader, err := tlsutil.ApplyClientCA(tlsConfig, s.cfg.TLS.ClientCAFile, s.cfg.TLS.RequireClientCert)
		if err != nil {
			return nil, fmt.Errorf("httpx: configure client CA: %w", err)
		}
		caReloader.SetReloadObserver(func(notAfter time.Time) { s.metrics.SetTLSClientCAExpiry("http", notAfter) })
	}
	return tlsConfig, nil
}

// Stop 优雅停机，先按 cfg.DrainDelay 等待摘流，再排空连接。
// 总截止时间为调用方 Context 与 cfg.ShutdownTimeout 中较早者。
func (s *Server) Stop(ctx context.Context) error {
	if s.srv == nil {
		return nil
	}
	if s.healthRegistry != nil {
		s.healthRegistry.SetReady(false)
	}
	timeout := s.cfg.ShutdownTimeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	sctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if s.cfg.DrainDelay > 0 {
		timer := time.NewTimer(s.cfg.DrainDelay)
		select {
		case <-timer.C:
		case <-sctx.Done():
			timer.Stop()
		}
	}
	shutdownErr := s.srv.Shutdown(sctx)
	if s.serveDone != nil {
		select {
		case <-s.serveDone:
		case <-sctx.Done():
			if shutdownErr == nil {
				shutdownErr = sctx.Err()
			}
		}
	}
	return shutdownErr
}

func (s *Server) reportServeError(err error) {
	s.log.Error("serve stopped", "err", err)
	if s.healthRegistry != nil {
		s.healthRegistry.SetReady(false)
	}
	select {
	case s.serveErrCh <- err:
	default:
	}
}

// Addr 返回实际监听地址（Start 后有效；addr 配 :0 时为随机端口）。
func (s *Server) Addr() string {
	s.lisMu.Lock()
	defer s.lisMu.Unlock()
	if s.lis == nil {
		return ""
	}
	return s.lis.Addr().String()
}
