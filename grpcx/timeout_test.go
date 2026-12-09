package grpcx_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/rapidgo/rapidgo/grpcx"
)

func TestUnaryTimeout(t *testing.T) {
	interceptor := grpcx.NewUnaryTimeout(20 * time.Millisecond)
	_, err := interceptor(context.Background(), nil, &grpc.UnaryServerInfo{FullMethod: "/svc/Slow"},
		func(ctx context.Context, _ any) (any, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		})
	if !errors.Is(err, context.DeadlineExceeded) || status.Code(grpcx.ErrorToStatus(err)) != codes.DeadlineExceeded {
		t.Fatalf("slow unary error = %v", err)
	}
}

func TestUnaryTimeoutFastAndHealthHandlers(t *testing.T) {
	interceptor := grpcx.NewUnaryTimeout(time.Hour)
	for _, tt := range []struct {
		method       string
		wantDeadline bool
	}{
		{method: "/svc/Fast", wantDeadline: true},
		{method: "/grpc.health.v1.Health/Check", wantDeadline: false},
	} {
		_, err := interceptor(context.Background(), nil, &grpc.UnaryServerInfo{FullMethod: tt.method},
			func(ctx context.Context, _ any) (any, error) {
				_, ok := ctx.Deadline()
				if ok != tt.wantDeadline {
					t.Fatalf("method %s deadline = %t", tt.method, ok)
				}
				return "ok", nil
			})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestUnaryTimeoutZeroPreservesContext(t *testing.T) {
	interceptor := grpcx.NewUnaryTimeout(0)
	_, err := interceptor(context.Background(), nil, &grpc.UnaryServerInfo{FullMethod: "/svc/Fast"},
		func(ctx context.Context, _ any) (any, error) {
			if _, ok := ctx.Deadline(); ok {
				t.Fatal("zero timeout should not add deadline")
			}
			return nil, nil
		})
	if err != nil {
		t.Fatal(err)
	}
}
