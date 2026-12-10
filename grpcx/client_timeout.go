package grpcx

import (
	"context"
	"time"

	"google.golang.org/grpc"
)

// NewUnaryClientTimeout 为一次 unary RPC 设置总超时，包含该调用的全部重试。
// timeout<=0 时不修改 Context；stream 不受此拦截器影响。
func NewUnaryClientTimeout(timeout time.Duration) grpc.UnaryClientInterceptor {
	return func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoker grpc.UnaryInvoker, callOpts ...grpc.CallOption) error {
		if timeout <= 0 {
			return invoker(ctx, method, req, reply, cc, callOpts...)
		}
		timedCtx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		return invoker(timedCtx, method, req, reply, cc, callOpts...)
	}
}
