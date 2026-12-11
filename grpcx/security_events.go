package grpcx

import (
	"context"
	"log/slog"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"

	"github.com/rapidgo/rapidgo/auth"
	"github.com/rapidgo/rapidgo/logx"
	"github.com/rapidgo/rapidgo/metrics"
)

// SecurityEvent 是 gRPC 安全相关拒绝事件。
type SecurityEvent struct {
	Time      time.Time  `json:"time"`
	Reason    string     `json:"reason"`
	Method    string     `json:"method"`
	Code      codes.Code `json:"code"`
	UserID    string     `json:"user_id,omitempty"`
	TenantID  string     `json:"tenant_id,omitempty"`
	Peer      string     `json:"peer,omitempty"`
	RequestID string     `json:"request_id,omitempty"`
}

// SecurityEventSink 消费 gRPC 安全事件，应快速返回。
type SecurityEventSink func(ctx context.Context, event SecurityEvent)

// NewUnarySecurityEvents 记录 Unauthenticated/PermissionDenied/ResourceExhausted 拒绝。
func NewUnarySecurityEvents(sink SecurityEventSink) grpc.UnaryServerInterceptor {
	return NewUnarySecurityEventsWithMetrics(sink, nil)
}

// NewUnarySecurityEventsWithMetrics 同时记录指标。
func NewUnarySecurityEventsWithMetrics(sink SecurityEventSink, m *metrics.Metrics) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		resp, err := handler(ctx, req)
		emitSecurityEvent(ctx, info.FullMethod, err, sink, m)
		return resp, err
	}
}

// NewStreamSecurityEvents 记录流式调用的安全拒绝。
func NewStreamSecurityEvents(sink SecurityEventSink) grpc.StreamServerInterceptor {
	return NewStreamSecurityEventsWithMetrics(sink, nil)
}

// NewStreamSecurityEventsWithMetrics 同时记录指标。
func NewStreamSecurityEventsWithMetrics(sink SecurityEventSink, m *metrics.Metrics) grpc.StreamServerInterceptor {
	return func(srv any, stream grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		err := handler(srv, stream)
		emitSecurityEvent(stream.Context(), info.FullMethod, err, sink, m)
		return err
	}
}

func emitSecurityEvent(ctx context.Context, method string, err error, sink SecurityEventSink, m *metrics.Metrics) {
	if err == nil || (sink == nil && m == nil) {
		return
	}
	code := status.Code(err)
	reason := ""
	switch code {
	case codes.Unauthenticated:
		reason = "unauthorized"
	case codes.PermissionDenied:
		reason = "forbidden"
	case codes.ResourceExhausted:
		reason = "resource_exhausted"
	default:
		return
	}
	if m != nil {
		m.RecordSecurityEvent("grpc", reason)
	}
	if sink == nil {
		return
	}
	principal, _ := auth.PrincipalFrom(ctx)
	peerAddr := ""
	if p, ok := peer.FromContext(ctx); ok && p.Addr != nil {
		peerAddr = p.Addr.String()
	}
	requestID := ""
	if md, ok := metadata.FromIncomingContext(ctx); ok {
		if values := md.Get("x-request-id"); len(values) > 0 {
			requestID = values[0]
		}
	}
	sink(ctx, SecurityEvent{
		Time: time.Now().UTC(), Reason: reason, Method: method, Code: code,
		UserID: principal.UserID, TenantID: principal.TenantID, Peer: peerAddr, RequestID: requestID,
	})
}

// SecurityLog 将 gRPC 安全事件写入 WARN 日志。
func SecurityLog(log *slog.Logger) SecurityEventSink {
	if log == nil {
		log = slog.Default()
	}
	log = logx.Component(log, "grpc-security")
	return func(ctx context.Context, event SecurityEvent) {
		log.WarnContext(ctx, "grpc security event",
			"reason", event.Reason, "method", event.Method, "code", event.Code.String(),
			"user_id", event.UserID, "tenant_id", event.TenantID, "peer", event.Peer,
			"request_id", event.RequestID)
	}
}
