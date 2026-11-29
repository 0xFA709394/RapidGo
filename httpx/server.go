package httpx

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/rapidgo/rapidgo/config"
	"github.com/rapidgo/rapidgo/logx"
)

// Server 实现 rapidgo.Component 的 HTTP 服务组件。
// Start 同步完成端口监听（地址冲突立即报错），Serve 在后台 goroutine 承载。
type Server struct {
	cfg            config.HTTP
	log            *slog.Logger
	router         *Router
	srv            *http.Server
	lis            net.Listener
	lisMu          sync.Mutex
	metricsConfig  bool
	metricsHandler http.Handler
}

// NewServer 创建 HTTP 服务组件；路由通过 s.Router() 注册后再 Start。
func NewServer(cfg config.HTTP, log *slog.Logger) *Server {
	if log == nil {
		log = slog.Default()
	}
	s := &Server{
		cfg:    cfg,
		log:    logx.Component(log, "http"),
		router: NewRouter(),
	}
	s.router.SetLogger(log)
	return s
}

// WithMetricsEndpoint 启用 /metrics 端点并指定处理器（一般传 metrics.Metrics.Handler()）。
func (s *Server) WithMetricsEndpoint(h http.Handler) *Server {
	s.metricsConfig = true
	s.metricsHandler = h
	return s
}

// Router 返回路由器，供业务注册路由。
func (s *Server) Router() *Router { return s.router }

// Name 组件名。
func (s *Server) Name() string { return "http" }

// Start 同步监听端口（fail fast）并开始服务；立即返回，阻塞部分由 goroutine 承载。
func (s *Server) Start(ctx context.Context) error {
	if s.metricsConfig && s.cfg.MetricsEnabled && s.metricsHandler != nil {
		s.router.HandleRaw(http.MethodGet, "/metrics", s.metricsHandler)
	}
	lis, err := net.Listen("tcp", s.cfg.Addr)
	if err != nil {
		return fmt.Errorf("httpx: listen %s: %w", s.cfg.Addr, err)
	}
	s.lisMu.Lock()
	s.lis = lis
	s.lisMu.Unlock()

	s.srv = &http.Server{
		Addr:              s.cfg.Addr,
		Handler:           s.router,
		ReadTimeout:       s.cfg.ReadTimeout,
		WriteTimeout:      s.cfg.WriteTimeout,
		IdleTimeout:       s.cfg.IdleTimeout,
		ReadHeaderTimeout: 10 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return ctx },
	}

	s.log.Info("listening", "addr", lis.Addr().String())
	go func() {
		var err error
		if s.tlsEnabled() {
			err = s.srv.ServeTLS(lis, s.cfg.TLS.CertFile, s.cfg.TLS.KeyFile)
		} else {
			err = s.srv.Serve(lis)
		}
		if err != nil && err != http.ErrServerClosed {
			s.log.Error("serve stopped", "err", err)
		}
	}()
	return nil
}

func (s *Server) tlsEnabled() bool {
	return s.cfg.TLS.CertFile != "" && s.cfg.TLS.KeyFile != ""
}

// Stop 优雅停机，超时由 cfg.ShutdownTimeout 控制。
func (s *Server) Stop(ctx context.Context) error {
	if s.srv == nil {
		return nil
	}
	timeout := s.cfg.ShutdownTimeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	sctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return s.srv.Shutdown(sctx)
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
