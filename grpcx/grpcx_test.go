package grpcx_test

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/rapidgo/rapidgo/config"
	"github.com/rapidgo/rapidgo/grpcx"
)

type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }

func newServer(t *testing.T, cfg config.GRPC) *grpcx.Server {
	t.Helper()
	s := grpcx.NewServer(cfg, slog.New(slog.NewTextHandler(&discard{}, nil)))
	if err := s.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = s.Stop(ctx)
	})
	return s
}

func TestGRPCHealthCheck(t *testing.T) {
	s := newServer(t, config.GRPC{Addr: "127.0.0.1:59091", Reflect: true})
	if s.Name() != "grpc" {
		t.Fatalf("unexpected name: %s", s.Name())
	}
	conn, err := grpc.NewClient("127.0.0.1:59091", grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	client := healthpb.NewHealthClient(conn)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	resp, err := client.Check(ctx, &healthpb.HealthCheckRequest{})
	if err != nil {
		t.Fatalf("health check: %v", err)
	}
	if resp.Status != healthpb.HealthCheckResponse_SERVING {
		t.Fatalf("unexpected status: %s", resp.Status)
	}
}

func TestGRPCAuthInterceptor(t *testing.T) {
	ic := grpcx.NewUnaryAuth("secret123")

	handler := func(ctx context.Context, req any) (any, error) { return "ok", nil }

	// 缺少 metadata -> Unauthenticated
	_, err := ic(context.Background(), nil, &grpc.UnaryServerInfo{FullMethod: "/svc/Method"}, handler)
	if status.Code(err) != codes.Unauthenticated {
		t.Fatalf("expected Unauthenticated, got %v", err)
	}

	// 错误 token -> Unauthenticated
	ctx := metadata.NewIncomingContext(context.Background(),
		metadata.MD{"authorization": []string{"Bearer wrong"}})
	_, err = ic(ctx, nil, &grpc.UnaryServerInfo{FullMethod: "/svc/Method"}, handler)
	if status.Code(err) != codes.Unauthenticated {
		t.Fatalf("expected Unauthenticated for wrong token, got %v", err)
	}

	// 正确 token -> 放行
	ctx = metadata.NewIncomingContext(context.Background(),
		metadata.MD{"authorization": []string{"Bearer secret123"}})
	resp, err := ic(ctx, nil, &grpc.UnaryServerInfo{FullMethod: "/svc/Method"}, handler)
	if err != nil || resp != "ok" {
		t.Fatalf("expected pass, got resp=%v err=%v", resp, err)
	}

	// health 探针白名单放行
	_, err = ic(context.Background(), nil, &grpc.UnaryServerInfo{FullMethod: "/grpc.health.v1.Health/Check"}, handler)
	if err != nil {
		t.Fatalf("health should bypass auth: %v", err)
	}
}

func TestGRPCRecoveryInterceptor(t *testing.T) {
	ic := grpcx.NewUnaryRecovery(slog.Default())
	panicking := func(ctx context.Context, req any) (any, error) { panic("boom") }
	_, err := ic(context.Background(), nil, &grpc.UnaryServerInfo{FullMethod: "/svc/Panic"}, panicking)
	if status.Code(err) != codes.Internal {
		t.Fatalf("expected Internal on panic, got %v", err)
	}
	ok := func(ctx context.Context, req any) (any, error) { return 42, errors.New("plain") }
	resp, err := ic(context.Background(), nil, &grpc.UnaryServerInfo{FullMethod: "/svc/Ok"}, ok)
	if resp != 42 {
		t.Fatalf("unexpected resp: %v", resp)
	}
}
