package grpcx

import (
	"context"
	"time"

	"google.golang.org/grpc"
)

// NewUnaryTimeout 为业务 unary RPC 设置服务端执行超时，health 探针不限制。
// timeout<=0 时不修改 Context；stream 不使用此拦截器，长流应由业务设置独立生命周期。
func NewUnaryTimeout(timeout time.Duration) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		if timeout <= 0 || isHealthMethod(info.FullMethod) {
			return handler(ctx, req)
		}
		timedCtx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		return handler(timedCtx, req)
	}
}
