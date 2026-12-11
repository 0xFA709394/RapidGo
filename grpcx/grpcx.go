// Package grpcx gRPC 服务组件：统一拦截器（recovery、访问日志、token 鉴权）、
// 默认注册 health 与 reflection，实现 rapidgo.Component。
package grpcx

import (
	"context"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"log/slog"
	"net"
	"os"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/reflection"
	"google.golang.org/grpc/status"

	"github.com/rapidgo/rapidgo/config"
	"github.com/rapidgo/rapidgo/internal/netlimit"
	"github.com/rapidgo/rapidgo/logx"
	"github.com/rapidgo/rapidgo/metrics"
)

// Server gRPC 服务组件。
type Server struct {
	cfg        config.GRPC
	log        *slog.Logger
	gs         *grpc.Server
	health     *health.Server
	lis        net.Listener
	registrars []func(*grpc.Server)

	extraInterceptors       []grpc.UnaryServerInterceptor
	extraStreamInterceptors []grpc.StreamServerInterceptor
	extraOptions            []grpc.ServerOption
	securitySink            SecurityEventSink
	securityMetrics         *metrics.Metrics
	externalListener        net.Listener
	serveErrCh              chan error
	serveDone               chan struct{}
}

// ServerOption gRPC 组件可选参数。
type ServerOption func(*Server)

// NewServer 创建组件；服务通过 Register 注册。
func NewServer(cfg config.GRPC, log *slog.Logger, opts ...ServerOption) *Server {
	if log == nil {
		log = slog.Default()
	}
	s := &Server{cfg: cfg, log: logx.Component(log, "grpc"), serveErrCh: make(chan error, 1)}
	for _, o := range opts {
		o(s)
	}
	return s
}

// WithUnaryInterceptor 追加业务 unary 拦截器（如指标）。
func WithUnaryInterceptor(ic grpc.UnaryServerInterceptor) ServerOption {
	return func(s *Server) { s.extraInterceptors = append(s.extraInterceptors, ic) }
}

// WithStreamInterceptor 追加业务 stream 拦截器（如 JWT、RBAC、指标）。
func WithStreamInterceptor(ic grpc.StreamServerInterceptor) ServerOption {
	return func(s *Server) { s.extraStreamInterceptors = append(s.extraStreamInterceptors, ic) }
}

// WithSecurityEventSink 记录 gRPC 认证/授权/资源耗尽拒绝事件。
func WithSecurityEventSink(sink SecurityEventSink) ServerOption {
	return func(s *Server) { s.securitySink = sink }
}

// WithSecurityMetrics 记录 gRPC 安全拒绝指标。
func WithSecurityMetrics(m *metrics.Metrics) ServerOption {
	return func(s *Server) { s.securityMetrics = m }
}

// WithServerOption 追加原始 grpc.ServerOption（如 OTel StatsHandler）。
func WithServerOption(opt grpc.ServerOption) ServerOption {
	return func(s *Server) { s.extraOptions = append(s.extraOptions, opt) }
}

// WithListener 指定已创建的监听器（测试、Unix socket、继承 FD 等场景）。
func (s *Server) WithListener(lis net.Listener) *Server {
	s.externalListener = lis
	return s
}

// Errors 返回异步 Serve 错误（缓冲 1，仅首个非正常关闭错误）。
func (s *Server) Errors() <-chan error { return s.serveErrCh }

// Done 在 Serve goroutine 退出后关闭。
func (s *Server) Done() <-chan struct{} { return s.serveDone }

// Register 登记服务注册函数，在 Start 时统一执行。
func (s *Server) Register(fn func(*grpc.Server)) {
	s.registrars = append(s.registrars, fn)
}

// Start 监听端口并开始服务；立即返回，阻塞部分由 goroutine 承载。
func (s *Server) Start(ctx context.Context) error {
	var transportCredentials credentials.TransportCredentials
	if s.cfg.TLS.CertFile != "" && s.cfg.TLS.KeyFile != "" {
		certificate, err := tls.LoadX509KeyPair(s.cfg.TLS.CertFile, s.cfg.TLS.KeyFile)
		if err != nil {
			return fmt.Errorf("grpcx: load TLS certificate: %w", err)
		}
		tlsConfig := &tls.Config{
			Certificates: []tls.Certificate{certificate},
			MinVersion:   tls.VersionTLS12,
		}
		if s.cfg.TLS.ClientCAFile != "" {
			pem, err := os.ReadFile(s.cfg.TLS.ClientCAFile)
			if err != nil {
				return fmt.Errorf("grpcx: read client CA: %w", err)
			}
			pool := x509.NewCertPool()
			if !pool.AppendCertsFromPEM(pem) {
				return fmt.Errorf("grpcx: client CA %s contains no valid certificate", s.cfg.TLS.ClientCAFile)
			}
			tlsConfig.ClientCAs = pool
			tlsConfig.ClientAuth = tls.VerifyClientCertIfGiven
			if s.cfg.TLS.RequireClientCert {
				tlsConfig.ClientAuth = tls.RequireAndVerifyClientCert
			}
		}
		transportCredentials = credentials.NewTLS(tlsConfig)
	}
	lis := s.externalListener
	if lis == nil {
		var err error
		lis, err = net.Listen("tcp", s.cfg.Addr)
		if err != nil {
			return fmt.Errorf("grpcx: listen %s: %w", s.cfg.Addr, err)
		}
	}
	if s.cfg.MaxConns > 0 {
		lis = netlimit.Limit(lis, s.cfg.MaxConns)
	}
	s.lis = lis

	ics := []grpc.UnaryServerInterceptor{NewUnaryRecovery(s.log)}
	if s.securitySink != nil || s.securityMetrics != nil {
		ics = append(ics, NewUnarySecurityEventsWithMetrics(s.securitySink, s.securityMetrics))
	}
	ics = append(ics, NewUnaryAccessLog(s.log), NewUnaryErrorMapper())
	if s.cfg.UnaryTimeout > 0 {
		ics = append(ics, NewUnaryTimeout(s.cfg.UnaryTimeout))
	}
	ics = append(ics, s.extraInterceptors...)
	streamIcs := []grpc.StreamServerInterceptor{NewStreamRecovery(s.log)}
	if s.securitySink != nil || s.securityMetrics != nil {
		streamIcs = append(streamIcs, NewStreamSecurityEventsWithMetrics(s.securitySink, s.securityMetrics))
	}
	streamIcs = append(streamIcs, NewStreamAccessLog(s.log), NewStreamErrorMapper())
	streamIcs = append(streamIcs, s.extraStreamInterceptors...)
	opts := []grpc.ServerOption{grpc.ChainUnaryInterceptor(ics...), grpc.ChainStreamInterceptor(streamIcs...)}
	if s.cfg.MaxRecvMsgSize > 0 {
		opts = append(opts, grpc.MaxRecvMsgSize(s.cfg.MaxRecvMsgSize))
	}
	if s.cfg.MaxSendMsgSize > 0 {
		opts = append(opts, grpc.MaxSendMsgSize(s.cfg.MaxSendMsgSize))
	}
	if s.cfg.MaxConcurrentStreams > 0 {
		opts = append(opts, grpc.MaxConcurrentStreams(s.cfg.MaxConcurrentStreams))
	}
	if s.cfg.KeepaliveTime > 0 || s.cfg.KeepaliveTimeout > 0 || s.cfg.MaxConnectionIdle > 0 || s.cfg.MaxConnectionAge > 0 {
		opts = append(opts, grpc.KeepaliveParams(keepalive.ServerParameters{
			Time:              s.cfg.KeepaliveTime,
			Timeout:           s.cfg.KeepaliveTimeout,
			MaxConnectionIdle: s.cfg.MaxConnectionIdle,
			MaxConnectionAge:  s.cfg.MaxConnectionAge,
		}))
	}
	if transportCredentials != nil {
		opts = append(opts, grpc.Creds(transportCredentials))
	}
	if s.cfg.AuthToken != "" {
		opts = append(opts,
			grpc.ChainUnaryInterceptor(NewUnaryAuth(s.cfg.AuthToken)),
			grpc.ChainStreamInterceptor(NewStreamAuth(s.cfg.AuthToken)),
		)
	}
	opts = append(opts, s.extraOptions...)
	s.gs = grpc.NewServer(opts...)

	// health 探针默认可用
	hs := health.NewServer()
	s.health = hs
	hs.SetServingStatus("", healthpb.HealthCheckResponse_SERVING)
	healthpb.RegisterHealthServer(s.gs, hs)
	for _, fn := range s.registrars {
		fn(s.gs)
	}
	if s.cfg.Reflect {
		reflection.Register(s.gs)
	}

	s.serveDone = make(chan struct{})
	s.log.Info("listening", "addr", s.cfg.Addr)
	go func() {
		defer close(s.serveDone)
		if err := s.gs.Serve(lis); err != nil && err != grpc.ErrServerStopped {
			s.reportServeError(err)
		}
	}()
	return nil
}

// Stop 优雅停机：先 GracefulStop，超时后强制 Stop 并返回 Context 错误。
func (s *Server) Stop(ctx context.Context) error {
	if s.gs == nil {
		return nil
	}
	if s.health != nil {
		s.health.SetServingStatus("", healthpb.HealthCheckResponse_NOT_SERVING)
	}
	done := make(chan struct{})
	go func() {
		s.gs.GracefulStop()
		close(done)
	}()
	var stopErr error
	select {
	case <-done:
	case <-ctx.Done():
		s.log.Warn("graceful stop timed out, forcing stop")
		s.gs.Stop()
		stopErr = ctx.Err()
	}
	if s.serveDone != nil {
		select {
		case <-s.serveDone:
		case <-ctx.Done():
			if stopErr == nil {
				stopErr = ctx.Err()
			}
		}
	}
	return stopErr
}

func (s *Server) reportServeError(err error) {
	s.log.Error("serve stopped", "err", err)
	if s.health != nil {
		s.health.SetServingStatus("", healthpb.HealthCheckResponse_NOT_SERVING)
	}
	select {
	case s.serveErrCh <- err:
	default:
	}
}

// Addr 返回实际监听地址（Start 后有效；addr 配 :0 时为随机端口）。
func (s *Server) Addr() string {
	if s.lis == nil {
		return ""
	}
	return s.lis.Addr().String()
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
		if isHealthMethod(info.FullMethod) {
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
	return len(raw) > len(prefix) && strings.EqualFold(raw[:len(prefix)], prefix) &&
		subtle.ConstantTimeCompare([]byte(raw[len(prefix):]), []byte(token)) == 1
}
