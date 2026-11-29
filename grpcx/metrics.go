package grpcx

import (
	"context"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/status"

	"github.com/rapidgo/rapidgo/metrics"
)

// NewUnaryMetrics gRPC 指标拦截器：按「方法 + 状态码」计数并记录延迟。
func NewUnaryMetrics(m *metrics.Metrics) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		start := time.Now()
		resp, err := handler(ctx, req)
		m.RecordGRPC(info.FullMethod, status.Code(err).String(), time.Since(start))
		return resp, err
	}
}
