package grpcx_test

import (
	"context"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"

	"github.com/rapidgo/rapidgo/auth"
	"github.com/rapidgo/rapidgo/grpcx"
)

func TestUnaryJWTWithKeyring(t *testing.T) {
	keyring, err := auth.NewTokenKeyring(map[string]string{"current": "secret"})
	if err != nil {
		t.Fatal(err)
	}
	interceptor := grpcx.NewUnaryJWTWithKeyring(keyring, auth.TokenOptions{}, nil)
	claims := auth.NewClaims("rapidgo", "grpc-user", nil, nil, time.Hour)
	token, err := auth.SignTokenWithKeyID("current", "secret", claims)
	if err != nil {
		t.Fatal(err)
	}
	ctx := metadata.NewIncomingContext(context.Background(), metadata.MD{
		"authorization": []string{"Bearer " + token},
	})
	called := false
	_, err = interceptor(ctx, nil, &grpc.UnaryServerInfo{FullMethod: "/svc/Method"},
		func(ctx context.Context, _ any) (any, error) {
			called = true
			principal, ok := auth.PrincipalFrom(ctx)
			if !ok || principal.UserID != "grpc-user" {
				t.Fatalf("principal = %#v, %t", principal, ok)
			}
			return "ok", nil
		})
	if err != nil || !called {
		t.Fatalf("keyring interceptor error = %v, called = %t", err, called)
	}
}
