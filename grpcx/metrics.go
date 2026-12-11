package grpcx

import (
	"context"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/rapidgo/rapidgo/metrics"
)

// NewUnaryMetrics gRPC 指标拦截器：按「方法 + 状态码」计数并记录延迟。
func NewUnaryMetrics(m *metrics.Metrics) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		start := time.Now()
		m.UnaryStarted()
		defer m.UnaryFinished()
		requestBytes := -1
		if msg, ok := req.(proto.Message); ok && msg != nil {
			requestBytes = proto.Size(msg)
		}
		resp, err := handler(ctx, req)
		responseBytes := -1
		if msg, ok := resp.(proto.Message); ok && msg != nil {
			responseBytes = proto.Size(msg)
		}
		m.RecordGRPCBytes(info.FullMethod, requestBytes, responseBytes)
		m.RecordGRPC(info.FullMethod, status.Code(err).String(), time.Since(start))
		return resp, err
	}
}

// NewStreamMetrics gRPC stream 指标拦截器：统计活跃流，并在结束时记录状态码和总耗时。
func NewStreamMetrics(m *metrics.Metrics) grpc.StreamServerInterceptor {
	return func(srv any, stream grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) (err error) {
		start := time.Now()
		m.StreamOpened()
		defer func() {
			recovered := recover()
			m.StreamClosed()
			code := status.Code(err)
			if recovered != nil {
				code = codes.Internal
			}
			m.RecordGRPC(info.FullMethod, code.String(), time.Since(start))
			if recovered != nil {
				panic(recovered)
			}
		}()
		return handler(srv, stream)
	}
}
