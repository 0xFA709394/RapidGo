package grpcx_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/rapidgo/rapidgo/grpcx"
)

func TestUnaryClientTimeoutCoversAllRetries(t *testing.T) {
	retry, err := grpcx.NewUnaryClientRetry(grpcx.ClientRetryOptions{
		MaxAttempts: 10, InitialBackoff: 5 * time.Millisecond, MaxBackoff: 5 * time.Millisecond,
		RetryAllMethods: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	timeout := grpcx.NewUnaryClientTimeout(25 * time.Millisecond)
	var calls atomic.Int32
	var timedCtx context.Context
	err = timeout(context.Background(), "/svc/Method", nil, nil, nil,
		func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, callOpts ...grpc.CallOption) error {
			timedCtx = ctx
			return retry(ctx, method, req, reply, cc,
				func(ctx context.Context, _ string, _, _ any, _ *grpc.ClientConn, _ ...grpc.CallOption) error {
					calls.Add(1)
					return status.Error(codes.Unavailable, "unavailable")
				}, callOpts...)
		})
	deadlineExpired := timedCtx != nil && timedCtx.Err() == context.DeadlineExceeded
	if err == nil || calls.Load() < 2 || !deadlineExpired {
		t.Fatalf("error = %v, calls = %d, deadline expired = %t", err, calls.Load(), deadlineExpired)
	}
}

func TestNewClientRejectsNegativeUnaryTimeout(t *testing.T) {
	if _, err := grpcx.NewClient("passthrough:///test", grpcx.ClientOptions{
		Insecure: true, UnaryTimeout: -time.Second,
	}); err == nil {
		t.Fatal("expected negative unary timeout error")
	}
}

func TestUnaryClientTimeoutZeroPreservesDeadline(t *testing.T) {
	interceptor := grpcx.NewUnaryClientTimeout(0)
	err := interceptor(context.Background(), "/svc/Method", nil, nil, nil,
		func(ctx context.Context, _ string, _, _ any, _ *grpc.ClientConn, _ ...grpc.CallOption) error {
			if _, ok := ctx.Deadline(); ok {
				t.Fatal("zero timeout should not add deadline")
			}
			return nil
		})
	if err != nil {
		t.Fatal(err)
	}
}
