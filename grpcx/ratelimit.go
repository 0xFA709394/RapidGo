package grpcx

import (
	"context"

	"github.com/rapidgo/rapidgo/ratelimit"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// NewUnaryRateLimit 对全部 unary 业务方法应用共享令牌桶，health 自动放行。
func NewUnaryRateLimit(limit ratelimit.Limit, burst int) grpc.UnaryServerInterceptor {
	limiter := newGRPCLimiter(limit, burst)
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		if !isHealthMethod(info.FullMethod) && !limiter.Allow() {
			return nil, status.Error(codes.ResourceExhausted, "rate limit exceeded")
		}
		return handler(ctx, req)
	}
}

// NewStreamRateLimit 在建立 stream 时应用共享令牌桶，health 自动放行；不限制单条消息频率。
func NewStreamRateLimit(limit ratelimit.Limit, burst int) grpc.StreamServerInterceptor {
	limiter := newGRPCLimiter(limit, burst)
	return func(srv any, stream grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		if !isHealthMethod(info.FullMethod) && !limiter.Allow() {
			return status.Error(codes.ResourceExhausted, "rate limit exceeded")
		}
		return handler(srv, stream)
	}
}

func newGRPCLimiter(limit ratelimit.Limit, burst int) *ratelimit.Limiter {
	if limit <= 0 {
		limit = 1
	}
	if burst <= 0 {
		burst = 1
	}
	return ratelimit.NewLimiter(limit, burst)
}
