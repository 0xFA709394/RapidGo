// Package grpcx gRPC 服务组件：统一拦截器（recovery、访问日志、token 鉴权）、
// 默认注册 health 与 reflection，实现 rapidgo.Component。
package grpcx

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/reflection"
	"google.golang.org/grpc/status"

	"github.com/rapidgo/rapidgo/config"
	"github.com/rapidgo/rapidgo/logx"
)

// Server gRPC 服务组件。
type Server struct {
	cfg        config.GRPC
	log        *slog.Logger
	gs         *grpc.Server
	lis        net.Listener
	registrars []func(*grpc.Server)

	extraInterceptors []grpc.UnaryServerInterceptor
	extraOptions      []grpc.ServerOption
}

// ServerOption gRPC 组件可选参数。
type ServerOption func(*Server)

// NewServer 创建组件；服务通过 Register 注册。
func NewServer(cfg config.GRPC, log *slog.Logger, opts ...ServerOption) *Server {
	if log == nil {
		log = slog.Default()
	}
	s := &Server{cfg: cfg, log: logx.Component(log, "grpc")}
	for _, o := range opts {
		o(s)
	}
	return s
}

// WithUnaryInterceptor 追加业务 unary 拦截器（如指标）。
func WithUnaryInterceptor(ic grpc.UnaryServerInterceptor) ServerOption {
	return func(s *Server) { s.extraInterceptors = append(s.extraInterceptors, ic) }
}

// WithServerOption 追加原始 grpc.ServerOption（如 OTel StatsHandler）。
func WithServerOption(opt grpc.ServerOption) ServerOption {
	return func(s *Server) { s.extraOptions = append(s.extraOptions, opt) }
}

// Register 登记服务注册函数，在 Start 时统一执行。
func (s *Server) Register(fn func(*grpc.Server)) {
	s.registrars = append(s.registrars, fn)
}

// Start 监听端口并开始服务；立即返回，阻塞部分由 goroutine 承载。
func (s *Server) Start(ctx context.Context) error {
	lis, err := net.Listen("tcp", s.cfg.Addr)
	if err != nil {
		return fmt.Errorf("grpcx: listen %s: %w", s.cfg.Addr, err)
	}
	s.lis = lis

	ics := []grpc.UnaryServerInterceptor{
		NewUnaryRecovery(s.log),
		NewUnaryAccessLog(s.log),
	}
	ics = append(ics, s.extraInterceptors...)
	opts := []grpc.ServerOption{grpc.ChainUnaryInterceptor(ics...)}
	if s.cfg.AuthToken != "" {
		opts = append(opts, grpc.ChainUnaryInterceptor(NewUnaryAuth(s.cfg.AuthToken)))
	}
	opts = append(opts, s.extraOptions...)
	s.gs = grpc.NewServer(opts...)

	// health 探针默认可用
	hs := health.NewServer()
	hs.SetServingStatus("", healthpb.HealthCheckResponse_SERVING)
	healthpb.RegisterHealthServer(s.gs, hs)
	for _, fn := range s.registrars {
		fn(s.gs)
	}
	if s.cfg.Reflect {
		reflection.Register(s.gs)
	}

	s.log.Info("listening", "addr", s.cfg.Addr)
	go func() {
		if err := s.gs.Serve(lis); err != nil {
			s.log.Error("serve stopped", "err", err)
		}
	}()
	return nil
}

// Stop 优雅停机：先 GracefulStop，超时后强制 Stop。
func (s *Server) Stop(ctx context.Context) error {
	if s.gs == nil {
		return nil
	}
	done := make(chan struct{})
	go func() {
		s.gs.GracefulStop()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		s.log.Warn("graceful stop timed out, forcing stop")
		s.gs.Stop()
		return nil
	}
}

// Name 组件名。
func (s *Server) Name() string { return "grpc" }

// ---- 拦截器 ----

// NewUnaryRecovery panic 恢复拦截器，转 Internal 错误。
func NewUnaryRecovery(log *slog.Logger) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (resp any, err error) {
		defer func() {
			if rec := recover(); rec != nil {
				logx.FromContext(ctx).Error("grpc panic recovered",
					"method", info.FullMethod, "panic", rec)
				err = status.Error(codes.Internal, "internal error")
			}
		}()
		return handler(ctx, req)
	}
}

// NewUnaryAccessLog 访问日志拦截器。
func NewUnaryAccessLog(log *slog.Logger) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		start := time.Now()
		resp, err := handler(ctx, req)
		logx.FromContext(ctx).Info("grpc access",
			"method", info.FullMethod,
			"code", status.Code(err).String(),
			"cost_ms", time.Since(start).Milliseconds(),
		)
		return resp, err
	}
}

// NewUnaryAuth token 鉴权拦截器：metadata 须携带 authorization: Bearer <token>；
// health 探针自动放行。
func NewUnaryAuth(token string) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		if info.FullMethod == "/grpc.health.v1.Health/Check" || info.FullMethod == "/grpc.health.v1.Health/Watch" {
			return handler(ctx, req)
		}
		md, ok := metadata.FromIncomingContext(ctx)
		if !ok {
			return nil, status.Error(codes.Unauthenticated, "missing metadata")
		}
		values := md.Get("authorization")
		if len(values) == 0 || !matchBearer(values[0], token) {
			return nil, status.Error(codes.Unauthenticated, "invalid token")
		}
		return handler(ctx, req)
	}
}

func matchBearer(raw, token string) bool {
	const prefix = "Bearer "
	return len(raw) > len(prefix) && raw[:len(prefix)] == prefix && raw[len(prefix):] == token
}
