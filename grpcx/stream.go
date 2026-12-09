package grpcx

import (
	"context"
	"log/slog"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/rapidgo/rapidgo/auth"
	"github.com/rapidgo/rapidgo/logx"
)

// NewStreamRecovery 恢复 stream panic 并返回 Internal。
func NewStreamRecovery(log *slog.Logger) grpc.StreamServerInterceptor {
	return func(srv any, stream grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) (err error) {
		defer func() {
			if recovered := recover(); recovered != nil {
				logx.FromContext(stream.Context()).Error("grpc stream panic recovered", "method", info.FullMethod, "panic", recovered)
				err = status.Error(codes.Internal, "internal error")
			}
		}()
		return handler(srv, stream)
	}
}

// NewStreamAccessLog 记录 stream 方法、最终状态码和总耗时。
func NewStreamAccessLog(log *slog.Logger) grpc.StreamServerInterceptor {
	return func(srv any, stream grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		started := time.Now()
		err := handler(srv, stream)
		logx.FromContext(stream.Context()).Info("grpc stream access",
			"method", info.FullMethod, "code", status.Code(err).String(), "cost_ms", time.Since(started).Milliseconds())
		return err
	}
}

// NewStreamAuth 校验静态 Bearer Token，health stream 自动放行。
func NewStreamAuth(token string) grpc.StreamServerInterceptor {
	return func(srv any, stream grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		if isHealthMethod(info.FullMethod) {
			return handler(srv, stream)
		}
		md, ok := metadata.FromIncomingContext(stream.Context())
		if !ok {
			return status.Error(codes.Unauthenticated, "missing metadata")
		}
		values := md.Get("authorization")
		if len(values) == 0 || !matchBearer(values[0], token) {
			return status.Error(codes.Unauthenticated, "invalid token")
		}
		return handler(srv, stream)
	}
}

// NewStreamJWT 校验 stream Bearer JWT 并注入 Principal。
func NewStreamJWT(secret string) grpc.StreamServerInterceptor {
	return newStreamJWT(secret, nil)
}

// NewStreamJWTWithRevoker 在 stream JWT 校验后检查 JTI 撤销状态。
func NewStreamJWTWithRevoker(secret string, revoker auth.TokenRevoker) grpc.StreamServerInterceptor {
	if revoker == nil {
		return func(any, grpc.ServerStream, *grpc.StreamServerInfo, grpc.StreamHandler) error {
			return status.Error(codes.Unavailable, "token revoker unavailable")
		}
	}
	return newStreamJWT(secret, revoker)
}

func newStreamJWT(secret string, revoker auth.TokenRevoker) grpc.StreamServerInterceptor {
	return func(srv any, stream grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		if isHealthMethod(info.FullMethod) {
			return handler(srv, stream)
		}
		ctx, err := jwtPrincipalContext(stream.Context(), secret, revoker)
		if err != nil {
			return err
		}
		return handler(srv, &principalStream{ServerStream: stream, ctx: ctx})
	}
}

// NewStreamJWTWithOptions 在 stream JWT 校验中增加 Issuer、Audience、Leeway 和可选撤销检查。
func NewStreamJWTWithOptions(secret string, opts auth.TokenOptions, revoker auth.TokenRevoker) grpc.StreamServerInterceptor {
	return func(srv any, stream grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		if isHealthMethod(info.FullMethod) {
			return handler(srv, stream)
		}
		ctx, err := jwtPrincipalContextWithOptions(stream.Context(), secret, opts, revoker)
		if err != nil {
			return err
		}
		return handler(srv, &principalStream{ServerStream: stream, ctx: ctx})
	}
}

// NewStreamJWTWithKeyring 使用 kid 多密钥验签，支持平滑轮换和撤销检查。
func NewStreamJWTWithKeyring(keys *auth.TokenKeyring, opts auth.TokenOptions, revoker auth.TokenRevoker) grpc.StreamServerInterceptor {
	return func(srv any, stream grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		if isHealthMethod(info.FullMethod) {
			return handler(srv, stream)
		}
		ctx, err := jwtPrincipalContextWithParser(stream.Context(), revoker, func(token string) (*auth.Claims, error) {
			return keys.ParseToken(token, opts)
		})
		if err != nil {
			return err
		}
		return handler(srv, &principalStream{ServerStream: stream, ctx: ctx})
	}
}

// NewStreamAPIKey 校验 stream metadata 中的 x-api-key 并注入 Principal。
func NewStreamAPIKey(authenticator auth.APIKeyAuthenticator) grpc.StreamServerInterceptor {
	return func(srv any, stream grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		if isHealthMethod(info.FullMethod) {
			return handler(srv, stream)
		}
		ctx, err := apiKeyPrincipalContext(stream.Context(), authenticator)
		if err != nil {
			return err
		}
		return handler(srv, &principalStream{ServerStream: stream, ctx: ctx})
	}
}

// NewStreamRequire 对除 health 外的全部 stream 方法执行相同授权策略。
func NewStreamRequire(requirement auth.Requirement) grpc.StreamServerInterceptor {
	return func(srv any, stream grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		if !isHealthMethod(info.FullMethod) {
			if err := auth.Check(stream.Context(), requirement); err != nil {
				return grpcAuthError(err)
			}
		}
		return handler(srv, stream)
	}
}

// NewStreamMethodRequire 按完整 stream 方法名执行不同授权策略，未列出的方法不检查权限。
func NewStreamMethodRequire(policies map[string]auth.Requirement) grpc.StreamServerInterceptor {
	return func(srv any, stream grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		requirement, ok := policies[info.FullMethod]
		if ok && !isHealthMethod(info.FullMethod) {
			if err := auth.Check(stream.Context(), requirement); err != nil {
				return grpcAuthError(err)
			}
		}
		return handler(srv, stream)
	}
}

// NewStreamRequireTenant 要求 stream 请求具有非空 TenantID，health 自动放行。
func NewStreamRequireTenant() grpc.StreamServerInterceptor {
	return func(srv any, stream grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		if !isHealthMethod(info.FullMethod) {
			if err := auth.CheckTenant(stream.Context(), ""); err != nil {
				return grpcAuthError(err)
			}
		}
		return handler(srv, stream)
	}
}

type principalStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (s *principalStream) Context() context.Context { return s.ctx }
