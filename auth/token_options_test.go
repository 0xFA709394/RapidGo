package auth_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/rapidgo/rapidgo/auth"
	"github.com/rapidgo/rapidgo/grpcx"
	"github.com/rapidgo/rapidgo/httpx/middleware"
)

func TestParseTokenWithOptions(t *testing.T) {
	token, err := auth.SignToken("secret", auth.NewClaimsWithAudience("rapidgo", "orders", "user-42", nil, nil, time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := auth.ParseTokenWithOptions("secret", token, auth.TokenOptions{Issuer: "rapidgo", Audience: "orders"}); err != nil {
		t.Fatal(err)
	}
	if _, err := auth.ParseTokenWithOptions("secret", token, auth.TokenOptions{Issuer: "other"}); err == nil {
		t.Fatal("expected issuer mismatch")
	}
	if _, err := auth.ParseTokenWithOptions("secret", token, auth.TokenOptions{Audience: "other"}); err == nil {
		t.Fatal("expected audience mismatch")
	}
}

func TestParseTokenLeeway(t *testing.T) {
	token, err := auth.SignToken("secret", auth.NewClaims("rapidgo", "user-42", nil, nil, -2*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := auth.ParseToken("secret", token); err == nil {
		t.Fatal("expected expired token error")
	}
	if _, err := auth.ParseTokenWithOptions("secret", token, auth.TokenOptions{Leeway: 5 * time.Second}); err != nil {
		t.Fatalf("leeway should accept recently expired token: %v", err)
	}
}

func TestJWTOptionsHTTPAndGRPC(t *testing.T) {
	token, _ := auth.SignToken("secret", auth.NewClaimsWithAudience("rapidgo", "orders", "user-42", nil, nil, time.Hour))
	opts := auth.TokenOptions{Issuer: "rapidgo", Audience: "orders"}
	handler := middleware.JWTWithOptions("secret", opts, nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	request := httptest.NewRequest(http.MethodGet, "/me", nil)
	request.Header.Set("Authorization", "Bearer "+token)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusNoContent {
		t.Fatalf("HTTP valid options response = %d", response.Code)
	}
	request = httptest.NewRequest(http.MethodGet, "/me", nil)
	request.Header.Set("Authorization", "Bearer "+token)
	response = httptest.NewRecorder()
	middleware.JWTWithOptions("secret", auth.TokenOptions{Issuer: "other"}, nil)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})).ServeHTTP(response, request)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("HTTP issuer mismatch response = %d", response.Code)
	}

	interceptor := grpcx.NewUnaryJWTWithOptions("secret", opts, nil)
	info := &grpc.UnaryServerInfo{FullMethod: "/order.v1.OrderService/GetOrder"}
	ctx := metadata.NewIncomingContext(context.Background(), metadata.Pairs("authorization", "Bearer "+token))
	if _, err := interceptor(ctx, nil, info, func(ctx context.Context, req any) (any, error) { return "ok", nil }); err != nil {
		t.Fatal(err)
	}
	interceptor = grpcx.NewUnaryJWTWithOptions("secret", auth.TokenOptions{Audience: "other"}, nil)
	if _, err := interceptor(ctx, nil, info, func(ctx context.Context, req any) (any, error) { return "ok", nil }); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("gRPC audience mismatch error = %v", err)
	}
}
