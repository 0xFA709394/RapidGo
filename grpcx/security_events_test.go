package grpcx_test

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"

	"github.com/rapidgo/rapidgo/auth"
	"github.com/rapidgo/rapidgo/grpcx"
	"github.com/rapidgo/rapidgo/metrics"
)

func TestUnarySecurityEvents(t *testing.T) {
	var events []grpcx.SecurityEvent
	ic := grpcx.NewUnarySecurityEvents(func(_ context.Context, event grpcx.SecurityEvent) {
		events = append(events, event)
	})
	ctx := auth.WithPrincipal(context.Background(), auth.Principal{UserID: "u1", TenantID: "t1"})
	ctx = peer.NewContext(ctx, &peer.Peer{Addr: &net.TCPAddr{IP: net.IPv4(10, 0, 0, 1), Port: 1234}})
	ctx = metadata.NewIncomingContext(ctx, metadata.Pairs("x-request-id", "req-1"))
	info := &grpc.UnaryServerInfo{FullMethod: "/pkg.Svc/Do"}
	if _, err := ic(ctx, nil, info, func(context.Context, any) (any, error) {
		return nil, status.Error(codes.PermissionDenied, "denied")
	}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("handler error = %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("events = %+v", events)
	}
	event := events[0]
	if event.Reason != "forbidden" || event.Code != codes.PermissionDenied || event.Method != info.FullMethod ||
		event.UserID != "u1" || event.TenantID != "t1" || event.RequestID != "req-1" || event.Peer == "" {
		t.Fatalf("event = %+v", event)
	}
	if _, err := ic(ctx, nil, info, func(context.Context, any) (any, error) { return "ok", nil }); err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 {
		t.Fatalf("success emitted event: %+v", events)
	}
}

type streamStub struct {
	grpc.ServerStream
	ctx context.Context
}

func (s *streamStub) Context() context.Context { return s.ctx }

func TestStreamSecurityEvents(t *testing.T) {
	var events []grpcx.SecurityEvent
	ic := grpcx.NewStreamSecurityEvents(func(_ context.Context, event grpcx.SecurityEvent) {
		events = append(events, event)
	})
	err := ic(nil, &streamStub{ctx: context.Background()}, &grpc.StreamServerInfo{FullMethod: "/pkg.Svc/Stream"},
		func(any, grpc.ServerStream) error { return status.Error(codes.Unauthenticated, "missing") })
	if status.Code(err) != codes.Unauthenticated || len(events) != 1 || events[0].Reason != "unauthorized" {
		t.Fatalf("err=%v events=%+v", err, events)
	}
}

func TestGRPCSecurityMetrics(t *testing.T) {
	m := metrics.New("grpctest")
	ic := grpcx.NewUnarySecurityEventsWithMetrics(nil, m)
	info := &grpc.UnaryServerInfo{FullMethod: "/pkg.Svc/Do"}
	_, _ = ic(context.Background(), nil, info, func(context.Context, any) (any, error) {
		return nil, status.Error(codes.PermissionDenied, "denied")
	})
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if !strings.Contains(rec.Body.String(), `grpctest_security_events_total{protocol="grpc",reason="forbidden"} 1`) {
		t.Fatalf("metrics missing:\n%s", rec.Body.String())
	}
}
