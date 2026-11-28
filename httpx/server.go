package httpx

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/rapidgo/rapidgo/config"
	"github.com/rapidgo/rapidgo/logx"
)

// Server 实现 rapidgo.Component 的 HTTP 服务组件。
type Server struct {
	cfg    config.HTTP
	log    *slog.Logger
	router *Router
	srv    *http.Server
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
	return s
}

// Router 返回路由器，供业务注册路由。
func (s *Server) Router() *Router { return s.router }

// Name 组件名。
func (s *Server) Name() string { return "http" }

// Start 启动 HTTP 监听；阻塞部分由 goroutine 承载，就绪后立即返回。
func (s *Server) Start(ctx context.Context) error {
	s.srv = &http.Server{
		Addr:         s.cfg.Addr,
		Handler:      s.router,
		ReadTimeout:  s.cfg.ReadTimeout,
		WriteTimeout: s.cfg.WriteTimeout,
		IdleTimeout:  s.cfg.IdleTimeout,
		BaseContext:  func(net.Listener) context.Context { return ctx },
	}
	errCh := make(chan error, 1)
	go func() {
		s.log.Info("listening", "addr", s.cfg.Addr)
		if err := s.srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			errCh <- err
		}
	}()
	// 端口监听失败快速失败：探测一下是否已在报错。
	select {
	case err := <-errCh:
		return fmt.Errorf("httpx: listen %s: %w", s.cfg.Addr, err)
	default:
	}
	return nil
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

var _ interface {
	Name() string
	Start(context.Context) error
	Stop(context.Context) error
} = (*Server)(nil)
