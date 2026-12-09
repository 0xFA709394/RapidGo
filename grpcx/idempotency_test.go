package grpcx_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/wrapperspb"

	"github.com/rapidgo/rapidgo/auth"
	"github.com/rapidgo/rapidgo/grpcx"
	"github.com/rapidgo/rapidgo/idempotency"
)

func testUnaryIdempotency(t *testing.T) grpc.UnaryServerInterceptor {
	t.Helper()
	interceptor, err := grpcx.NewUnaryIdempotency(idempotency.NewMemoryStore(), grpcx.UnaryIdempotencyOptions{
		WaitInterval: time.Millisecond,
		NewResponse:  func() proto.Message { return wrapperspb.String("") },
	})
	if err != nil {
		t.Fatal(err)
	}
	return interceptor
}

func TestUnaryIdempotencyReplaysProtobufResponse(t *testing.T) {
	interceptor := testUnaryIdempotency(t)
	calls := 0
	handler := func(ctx context.Context, req any) (any, error) {
		calls++
		return wrapperspb.String("created"), nil
	}
	info := &grpc.UnaryServerInfo{FullMethod: "/order.v1.OrderService/CreateOrder"}
	ctx := metadata.NewIncomingContext(context.Background(), metadata.Pairs("idempotency-key", "key-42"))
	request := wrapperspb.String("order-42")
	for i := 0; i < 2; i++ {
		response, err := interceptor(ctx, request, info, handler)
		if err != nil || response.(*wrapperspb.StringValue).Value != "created" {
			t.Fatalf("response %d = %#v, %v", i, response, err)
		}
	}
	if calls != 1 {
		t.Fatalf("handler calls = %d, want 1", calls)
	}
	if _, err := interceptor(ctx, wrapperspb.String("different"), info, handler); status.Code(err) != codes.AlreadyExists {
		t.Fatalf("different request error = %v", err)
	}
}

func TestUnaryIdempotencyMergesConcurrentCalls(t *testing.T) {
	interceptor := testUnaryIdempotency(t)
	var calls atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	handler := func(ctx context.Context, req any) (any, error) {
		if calls.Add(1) == 1 {
			close(started)
		}
		<-release
		return wrapperspb.String("created"), nil
	}
	info := &grpc.UnaryServerInfo{FullMethod: "/order.v1.OrderService/CreateOrder"}
	ctx := metadata.NewIncomingContext(context.Background(), metadata.Pairs("idempotency-key", "key-42"))
	const count = 10
	errs := make(chan error, count)
	var wg sync.WaitGroup
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			response, err := interceptor(ctx, wrapperspb.String("order-42"), info, handler)
			if err == nil && response.(*wrapperspb.StringValue).Value != "created" {
				err = errors.New("unexpected response")
			}
			errs <- err
		}()
	}
	<-started
	time.Sleep(20 * time.Millisecond)
	close(release)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("concurrent calls = %d, want 1", calls.Load())
	}
}

func TestUnaryIdempotencyReleasesFailureAndSeparatesUsers(t *testing.T) {
	interceptor := testUnaryIdempotency(t)
	calls := 0
	handler := func(ctx context.Context, req any) (any, error) {
		calls++
		if calls == 1 {
			return nil, errors.New("temporary")
		}
		return wrapperspb.String("created"), nil
	}
	info := &grpc.UnaryServerInfo{FullMethod: "/order.v1.OrderService/CreateOrder"}
	ctx := metadata.NewIncomingContext(context.Background(), metadata.Pairs("idempotency-key", "key-42"))
	if _, err := interceptor(ctx, wrapperspb.String("order-42"), info, handler); err == nil {
		t.Fatal("expected first failure")
	}
	if _, err := interceptor(ctx, wrapperspb.String("order-42"), info, handler); err != nil {
		t.Fatal(err)
	}
	otherCtx := metadata.NewIncomingContext(auth.WithPrincipal(ctx, auth.Principal{UserID: "other"}), metadata.MD{})
	if _, err := interceptor(otherCtx, wrapperspb.String("order-42"), info, handler); err != nil {
		t.Fatal(err)
	}
	if calls != 3 {
		t.Fatalf("calls = %d, want 3", calls)
	}
}

func TestUnaryIdempotencyRequiredKey(t *testing.T) {
	interceptor, err := grpcx.NewUnaryIdempotency(idempotency.NewMemoryStore(), grpcx.UnaryIdempotencyOptions{
		Required:    true,
		NewResponse: func() proto.Message { return wrapperspb.String("") },
	})
	if err != nil {
		t.Fatal(err)
	}
	info := &grpc.UnaryServerInfo{FullMethod: "/order.v1.OrderService/CreateOrder"}
	_, err = interceptor(context.Background(), wrapperspb.String("order"), info, func(context.Context, any) (any, error) {
		return wrapperspb.String("created"), nil
	})
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("missing key error = %v", err)
	}
}
