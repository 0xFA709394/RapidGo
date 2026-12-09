package grpcx_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/rapidgo/rapidgo/errorsx"
	"github.com/rapidgo/rapidgo/grpcx"
)

func TestErrorToStatus(t *testing.T) {
	existing := status.Error(codes.PermissionDenied, "keep original")
	if got := grpcx.ErrorToStatus(existing); got != existing {
		t.Fatalf("existing status changed: %v", got)
	}
	for _, tt := range []struct {
		err  error
		code codes.Code
	}{
		{err: errorsx.New(errorsx.CodeNotFound, "missing"), code: codes.NotFound},
		{err: errorsx.New(errorsx.CodeUnavailable, "down"), code: codes.Unavailable},
		{err: fmt.Errorf("call: %w", context.DeadlineExceeded), code: codes.DeadlineExceeded},
		{err: fmt.Errorf("handler: %w", status.Error(codes.NotFound, "missing")), code: codes.NotFound},
		{err: context.Canceled, code: codes.Canceled},
		{err: errors.New("plain"), code: codes.Internal},
	} {
		if got := grpcx.ErrorToStatus(tt.err); status.Code(got) != tt.code {
			t.Fatalf("ErrorToStatus(%v) = %v, want %s", tt.err, got, tt.code)
		}
	}
	if got := grpcx.ErrorToStatus(nil); got != nil {
		t.Fatalf("nil error = %v", got)
	}
}

func TestUnaryErrorMapper(t *testing.T) {
	interceptor := grpcx.NewUnaryErrorMapper()
	_, err := interceptor(context.Background(), nil, &grpc.UnaryServerInfo{},
		func(context.Context, any) (any, error) {
			return nil, errorsx.New(errorsx.CodeNotFound, "order missing")
		})
	if status.Code(err) != codes.NotFound {
		t.Fatalf("unary error = %v", err)
	}
}

type errorStreamService struct{ err error }

func (s *errorStreamService) Watch(*emptypb.Empty, grpc.ServerStream) error { return s.err }

func TestStreamErrorMapper(t *testing.T) {
	service := &errorStreamService{err: errorsx.New(errorsx.CodeNotFound, "stream missing")}
	dialOptions := startTestStreamServer(t, service, grpcx.NewStreamErrorMapper())
	connection := newTestStreamConnection(t, dialOptions)
	if err := invokeTestStream(context.Background(), connection); status.Code(err) != codes.NotFound {
		t.Fatalf("stream error = %v", err)
	}
}
