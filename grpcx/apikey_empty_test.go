package grpcx_test

import (
	"context"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/rapidgo/rapidgo/auth"
	"github.com/rapidgo/rapidgo/grpcx"
)

func TestGRPCAPIKeyRejectsEmptyPrincipal(t *testing.T) {
	interceptor := grpcx.NewUnaryAPIKey(func(context.Context, string) (auth.Principal, error) {
		return auth.Principal{}, nil
	})
	ctx := metadata.NewIncomingContext(context.Background(), metadata.MD{"x-api-key": []string{"secret"}})
	_, err := interceptor(ctx, nil, &grpc.UnaryServerInfo{FullMethod: "/svc/Method"},
		func(context.Context, any) (any, error) {
			t.Fatal("handler should not run for empty principal")
			return nil, nil
		})
	if status.Code(err) != codes.Unauthenticated {
		t.Fatalf("empty principal error = %v", err)
	}
}
