package grpcx_test

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/rapidgo/rapidgo/redisx"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/rapidgo/rapidgo/auth"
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

	ctx = metadata.NewIncomingContext(context.Background(),
		metadata.MD{"authorization": []string{"bearer secret123"}})
	resp, err = ic(ctx, nil, &grpc.UnaryServerInfo{FullMethod: "/svc/Method"}, handler)
	if err != nil || resp != "ok" {
		t.Fatalf("expected case-insensitive scheme to pass, got resp=%v err=%v", resp, err)
	}

	// health 探针白名单放行
	_, err = ic(context.Background(), nil, &grpc.UnaryServerInfo{FullMethod: "/grpc.health.v1.Health/Check"}, handler)
	if err != nil {
		t.Fatalf("health should bypass auth: %v", err)
	}
}

func TestGRPCJWTAndMethodAuthorization(t *testing.T) {
	jwtIC := grpcx.NewUnaryJWT("secret")
	method := "/order.v1.OrderService/CreateOrder"
	authzIC := grpcx.NewUnaryMethodRequire(map[string]auth.Requirement{
		method: {Permissions: []string{"order:write"}},
	})
	info := &grpc.UnaryServerInfo{FullMethod: method}
	handler := func(ctx context.Context, req any) (any, error) {
		return auth.UserIDFrom(ctx), nil
	}
	invoke := func(ctx context.Context) (any, error) {
		return jwtIC(ctx, nil, info, func(ctx context.Context, req any) (any, error) {
			return authzIC(ctx, req, info, handler)
		})
	}

	_, err := invoke(context.Background())
	if status.Code(err) != codes.Unauthenticated {
		t.Fatalf("missing token error = %v", err)
	}

	readerToken, err := auth.SignToken("secret", auth.NewClaims("test", "reader", nil, []string{"order:read"}, time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	readerCtx := metadata.NewIncomingContext(context.Background(), metadata.Pairs("authorization", "Bearer "+readerToken))
	_, err = invoke(readerCtx)
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("reader error = %v, want PermissionDenied", err)
	}

	writerToken, err := auth.SignToken("secret", auth.NewClaims("test", "writer", nil, []string{"order:write"}, time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	writerCtx := metadata.NewIncomingContext(context.Background(), metadata.Pairs("authorization", "bearer "+writerToken))
	resp, err := invoke(writerCtx)
	if err != nil || resp != "writer" {
		t.Fatalf("writer response = %v, %v", resp, err)
	}

	publicInfo := &grpc.UnaryServerInfo{FullMethod: "/order.v1.OrderService/Public"}
	resp, err = authzIC(context.Background(), nil, publicInfo, handler)
	if err != nil || resp != "" {
		t.Fatalf("unlisted method = %v, %v", resp, err)
	}
}

func TestGRPCJWTRevocation(t *testing.T) {
	mr := miniredis.RunT(t)
	revoker, err := auth.NewRedisTokenRevoker(redisx.NewClient(redisx.Options{Addr: mr.Addr()}), "")
	if err != nil {
		t.Fatal(err)
	}
	token, err := auth.SignToken("secret", auth.NewClaims("test", "user-42", nil, nil, time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	claims, _ := auth.ParseToken("secret", token)
	interceptor := grpcx.NewUnaryJWTWithRevoker("secret", revoker)
	info := &grpc.UnaryServerInfo{FullMethod: "/user.v1.UserService/Me"}
	handler := func(ctx context.Context, req any) (any, error) { return "ok", nil }
	ctx := metadata.NewIncomingContext(context.Background(), metadata.Pairs("authorization", "Bearer "+token))
	if _, err := interceptor(ctx, nil, info, handler); err != nil {
		t.Fatal(err)
	}
	if err := revoker.Revoke(context.Background(), claims.ID, time.Hour); err != nil {
		t.Fatal(err)
	}
	if _, err := interceptor(ctx, nil, info, handler); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("revoked token error = %v", err)
	}
	mr.Close()
	otherToken, _ := auth.SignToken("secret", auth.NewClaims("test", "user-43", nil, nil, time.Hour))
	otherCtx := metadata.NewIncomingContext(context.Background(), metadata.Pairs("authorization", "Bearer "+otherToken))
	if _, err := interceptor(otherCtx, nil, info, handler); status.Code(err) != codes.Unavailable {
		t.Fatalf("revoker failure error = %v", err)
	}
}

func TestGRPCAPIKeyAuthentication(t *testing.T) {
	authenticator, err := auth.NewStaticAPIKeys(map[string]auth.Principal{
		"service-secret": {UserID: "billing", Permissions: []string{"order:read"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	apiKeyIC := grpcx.NewUnaryAPIKey(authenticator)
	requireIC := grpcx.NewUnaryRequire(auth.Requirement{Permissions: []string{"order:read"}})
	info := &grpc.UnaryServerInfo{FullMethod: "/order.v1.OrderService/GetOrder"}
	handler := func(ctx context.Context, req any) (any, error) {
		return auth.UserIDFrom(ctx), nil
	}
	invoke := func(ctx context.Context) (any, error) {
		return apiKeyIC(ctx, nil, info, func(ctx context.Context, req any) (any, error) {
			return requireIC(ctx, req, info, handler)
		})
	}
	if _, err := invoke(context.Background()); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("missing key error = %v", err)
	}
	ctx := metadata.NewIncomingContext(context.Background(), metadata.Pairs("x-api-key", "service-secret"))
	resp, err := invoke(ctx)
	if err != nil || resp != "billing" {
		t.Fatalf("valid key response = %v, %v", resp, err)
	}
	wrongCtx := metadata.NewIncomingContext(context.Background(), metadata.Pairs("x-api-key", "wrong"))
	if _, err := invoke(wrongCtx); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("wrong key error = %v", err)
	}
	healthInfo := &grpc.UnaryServerInfo{FullMethod: "/grpc.health.v1.Health/Check"}
	if _, err := apiKeyIC(context.Background(), nil, healthInfo, handler); err != nil {
		t.Fatalf("health bypass error = %v", err)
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

func TestGRPCMaxRecvMsgSize(t *testing.T) {
	s := newServer(t, config.GRPC{Addr: "127.0.0.1:0", MaxRecvMsgSize: 1})
	conn, err := grpc.NewClient(s.Addr(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	client := healthpb.NewHealthClient(conn)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, err = client.Check(ctx, &healthpb.HealthCheckRequest{Service: strings.Repeat("x", 64)})
	if status.Code(err) != codes.ResourceExhausted {
		t.Fatalf("error = %v, want ResourceExhausted", err)
	}
}
