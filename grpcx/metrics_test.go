package grpcx_test

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"google.golang.org/grpc"

	"github.com/rapidgo/rapidgo/config"
	"github.com/rapidgo/rapidgo/grpcx"
	"github.com/rapidgo/rapidgo/metrics"
)

func TestGRPCUnaryInflightGauge(t *testing.T) {
	m := metrics.New("test")
	entered := make(chan struct{})
	release := make(chan struct{})
	interceptor := grpcx.NewUnaryMetrics(m)
	handler := func(context.Context, any) (any, error) {
		close(entered)
		<-release
		return nil, nil
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = interceptor(context.Background(), nil, &grpc.UnaryServerInfo{FullMethod: "/test.Service/Do"}, handler)
	}()
	<-entered
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if !strings.Contains(rec.Body.String(), "test_grpc_unary_active 1") {
		t.Fatalf("unary active should be 1:\n%s", rec.Body.String())
	}
	close(release)
	<-done
	rec = httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if !strings.Contains(rec.Body.String(), "test_grpc_unary_active 0") {
		t.Fatalf("unary active should be 0:\n%s", rec.Body.String())
	}
}

func TestGRPCStreamLimitMetric(t *testing.T) {
	m := metrics.New("test")
	server := grpcx.NewServer(config.GRPC{Addr: "127.0.0.1:0", MaxConcurrentStreams: 16},
		slog.New(slog.NewTextHandler(io.Discard, nil)), grpcx.WithSecurityMetrics(m))
	if err := server.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer server.Stop(context.Background())
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if !strings.Contains(rec.Body.String(), "test_grpc_concurrent_streams_limit 16") {
		t.Fatalf("stream limit metric missing:\n%s", rec.Body.String())
	}
}
