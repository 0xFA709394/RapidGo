package grpcx_test

import (
	"context"
	"strings"
	"testing"

	"github.com/rapidgo/rapidgo/ratelimit"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/rapidgo/rapidgo/grpcx"
	"github.com/rapidgo/rapidgo/metrics"
)

func TestUnaryRateLimit(t *testing.T) {
	interceptor := grpcx.NewUnaryRateLimit(ratelimit.Limit(0.001), 1)
	info := &grpc.UnaryServerInfo{FullMethod: "/test.v1.TestService/Call"}
	calls := 0
	handler := func(ctx context.Context, req any) (any, error) {
		calls++
		return "ok", nil
	}
	if _, err := interceptor(context.Background(), nil, info, handler); err != nil {
		t.Fatal(err)
	}
	if _, err := interceptor(context.Background(), nil, info, handler); status.Code(err) != codes.ResourceExhausted {
		t.Fatalf("second call error = %v", err)
	}
	healthInfo := &grpc.UnaryServerInfo{FullMethod: "/grpc.health.v1.Health/Check"}
	if _, err := interceptor(context.Background(), nil, healthInfo, handler); err != nil {
		t.Fatalf("health bypass error = %v", err)
	}
	if calls != 2 {
		t.Fatalf("handler calls = %d, want 2", calls)
	}
}

func TestStreamRateLimitAndMetrics(t *testing.T) {
	m := metrics.New("testapp")
	service := &testStreamImpl{}
	dialOptions := startTestStreamServer(t, service,
		grpcx.NewStreamMetrics(m),
		grpcx.NewStreamRateLimit(ratelimit.Limit(0.001), 1),
	)
	connection := newTestStreamConnection(t, dialOptions)
	if err := invokeTestStream(context.Background(), connection); err != nil {
		t.Fatal(err)
	}
	if err := invokeTestStream(context.Background(), connection); status.Code(err) != codes.ResourceExhausted {
		t.Fatalf("second stream error = %v", err)
	}
	body := scrapeMetrics(m)
	for _, expected := range []string{
		`testapp_grpc_requests_total{code="OK",method="/test.v1.TestService/Watch"} 1`,
		`testapp_grpc_requests_total{code="ResourceExhausted",method="/test.v1.TestService/Watch"} 1`,
		"testapp_grpc_streams_active 0",
	} {
		if !strings.Contains(body, expected) {
			t.Fatalf("rate limit metrics missing %q:\n%s", expected, body)
		}
	}
}
