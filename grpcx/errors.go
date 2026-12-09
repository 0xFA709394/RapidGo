package grpcx

import (
	"context"
	"errors"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/rapidgo/rapidgo/errorsx"
)

// ErrorToStatus 将业务错误和 Context 错误映射为标准 gRPC 状态；已有 status 错误原样保留。
func ErrorToStatus(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return status.Error(codes.DeadlineExceeded, "request timeout")
	}
	if errors.Is(err, context.Canceled) {
		return status.Error(codes.Canceled, "request canceled")
	}
	if _, ok := status.FromError(err); ok {
		return err
	}
	e := errorsx.From(err)
	return status.Error(e.GRPCCode(), e.Msg)
}

// NewUnaryErrorMapper 将普通 unary 业务错误映射为统一 gRPC 状态码。
func NewUnaryErrorMapper() grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		resp, err := handler(ctx, req)
		return resp, ErrorToStatus(err)
	}
}

// NewStreamErrorMapper 将普通 stream 业务错误映射为统一 gRPC 状态码。
func NewStreamErrorMapper() grpc.StreamServerInterceptor {
	return func(srv any, stream grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		return ErrorToStatus(handler(srv, stream))
	}
}
