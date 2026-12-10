package grpcx

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// ClientRetryOptions 控制 gRPC 客户端重试。未声明为幂等的方法默认不重试。
type ClientRetryOptions struct {
	MaxAttempts       int
	InitialBackoff    time.Duration
	MaxBackoff        time.Duration
	IdempotentMethods map[string]bool
	RetryAllMethods   bool
	RetryCodes        []codes.Code
}

// ClientOptions 配置 gRPC ClientConn。必须显式选择 Credentials 或 Insecure。
type ClientOptions struct {
	Credentials        credentials.TransportCredentials
	Insecure           bool
	BearerToken        string
	APIKey             string
	UnaryTimeout       time.Duration
	Retry              ClientRetryOptions
	UnaryInterceptors  []grpc.UnaryClientInterceptor
	StreamInterceptors []grpc.StreamClientInterceptor
	DialOptions        []grpc.DialOption
}

// NewClient 创建带认证 metadata 和 OTel 的 ClientConn。grpc.NewClient 不阻塞建连，
// 首次 RPC 失败由调用方处理；关闭连接由调用方负责。
func NewClient(target string, opts ClientOptions) (*grpc.ClientConn, error) {
	if target == "" {
		return nil, errors.New("grpcx: client target required")
	}
	if opts.UnaryTimeout < 0 {
		return nil, errors.New("grpcx: client unary timeout must not be negative")
	}
	if opts.Insecure && opts.Credentials != nil {
		return nil, errors.New("grpcx: insecure and credentials are mutually exclusive")
	}
	var transport credentials.TransportCredentials
	switch {
	case opts.Insecure:
		transport = insecure.NewCredentials()
	case opts.Credentials != nil:
		transport = opts.Credentials
	default:
		return nil, errors.New("grpcx: client credentials or explicit insecure required")
	}
	retry, err := NewUnaryClientRetry(opts.Retry)
	if err != nil {
		return nil, err
	}
	unary := make([]grpc.UnaryClientInterceptor, 0, 3+len(opts.UnaryInterceptors))
	if opts.UnaryTimeout > 0 {
		unary = append(unary, NewUnaryClientTimeout(opts.UnaryTimeout))
	}
	unary = append(unary, newClientMetadata(opts.BearerToken, opts.APIKey), retry)
	unary = append(unary, opts.UnaryInterceptors...)
	dialOptions := []grpc.DialOption{
		grpc.WithTransportCredentials(transport),
		grpc.WithStatsHandler(otelgrpc.NewClientHandler()),
		grpc.WithChainUnaryInterceptor(unary...),
	}
	stream := []grpc.StreamClientInterceptor{newClientStreamMetadata(opts.BearerToken, opts.APIKey)}
	stream = append(stream, opts.StreamInterceptors...)
	dialOptions = append(dialOptions, grpc.WithChainStreamInterceptor(stream...))
	dialOptions = append(dialOptions, opts.DialOptions...)
	connection, err := grpc.NewClient(target, dialOptions...)
	if err != nil {
		return nil, fmt.Errorf("grpcx: new client %s: %w", target, err)
	}
	return connection, nil
}

// NewUnaryClientRetry 创建按方法幂等声明重试的 unary 拦截器。默认仅对
// Unavailable、ResourceExhausted 重试，最多 3 次，退避 100ms 至 1s。
func NewUnaryClientRetry(opts ClientRetryOptions) (grpc.UnaryClientInterceptor, error) {
	if opts.MaxAttempts < 0 || opts.InitialBackoff < 0 || opts.MaxBackoff < 0 {
		return nil, errors.New("grpcx: client retry options must not be negative")
	}
	if opts.MaxAttempts == 0 {
		opts.MaxAttempts = 3
	}
	if opts.InitialBackoff == 0 {
		opts.InitialBackoff = 100 * time.Millisecond
	}
	if opts.MaxBackoff == 0 {
		opts.MaxBackoff = time.Second
	}
	if opts.MaxBackoff < opts.InitialBackoff {
		opts.MaxBackoff = opts.InitialBackoff
	}
	methods := make(map[string]bool, len(opts.IdempotentMethods))
	for method, idempotent := range opts.IdempotentMethods {
		methods[method] = idempotent
	}
	retryCodes := append([]codes.Code(nil), opts.RetryCodes...)
	if len(retryCodes) == 0 {
		retryCodes = []codes.Code{codes.Unavailable, codes.ResourceExhausted}
	}
	allowedCodes := make(map[codes.Code]bool, len(retryCodes))
	for _, code := range retryCodes {
		allowedCodes[code] = true
	}
	return func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoker grpc.UnaryInvoker, callOpts ...grpc.CallOption) error {
		for attempt := 1; attempt <= opts.MaxAttempts; attempt++ {
			err := invoker(ctx, method, req, reply, cc, callOpts...)
			if err == nil {
				return nil
			}
			if ctx.Err() != nil {
				return err
			}
			retryableMethod := opts.RetryAllMethods || methods[method]
			if !retryableMethod || !allowedCodes[status.Code(err)] || attempt == opts.MaxAttempts {
				return err
			}
			timer := time.NewTimer(clientBackoff(opts.InitialBackoff, opts.MaxBackoff, attempt))
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
		}
		return nil
	}, nil
}

func newClientMetadata(token, apiKey string) grpc.UnaryClientInterceptor {
	return func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoker grpc.UnaryInvoker, callOpts ...grpc.CallOption) error {
		if token != "" {
			ctx = metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+token)
		}
		if apiKey != "" {
			ctx = metadata.AppendToOutgoingContext(ctx, "x-api-key", apiKey)
		}
		return invoker(ctx, method, req, reply, cc, callOpts...)
	}
}

func newClientStreamMetadata(token, apiKey string) grpc.StreamClientInterceptor {
	return func(ctx context.Context, desc *grpc.StreamDesc, cc *grpc.ClientConn, method string, streamer grpc.Streamer, callOpts ...grpc.CallOption) (grpc.ClientStream, error) {
		if token != "" {
			ctx = metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+token)
		}
		if apiKey != "" {
			ctx = metadata.AppendToOutgoingContext(ctx, "x-api-key", apiKey)
		}
		return streamer(ctx, desc, cc, method, callOpts...)
	}
}

func clientBackoff(initial, maximum time.Duration, attempt int) time.Duration {
	backoff := initial
	for i := 1; i < attempt && backoff < maximum; i++ {
		if backoff > maximum/2 {
			return maximum
		}
		backoff *= 2
	}
	if backoff > maximum {
		return maximum
	}
	return backoff
}
