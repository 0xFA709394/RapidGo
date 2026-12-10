package grpcx

import (
	"context"
	"errors"
	"strings"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/rapidgo/rapidgo/auth"
	"github.com/rapidgo/rapidgo/errorsx"
)

// NewUnaryJWT 校验 metadata 中的 Bearer JWT，并将统一身份写入 context。
// health 探针自动放行，应与 NewUnaryRequire 或 NewUnaryMethodRequire 组合使用。
func NewUnaryJWT(secret string) grpc.UnaryServerInterceptor {
	return newUnaryJWT(secret, nil)
}

// NewUnaryJWTWithRevoker 在 JWT 校验后检查 JTI 撤销状态，health 自动放行。
func NewUnaryJWTWithRevoker(secret string, revoker auth.TokenRevoker) grpc.UnaryServerInterceptor {
	if revoker == nil {
		return func(context.Context, any, *grpc.UnaryServerInfo, grpc.UnaryHandler) (any, error) {
			return nil, status.Error(codes.Unavailable, "token revoker unavailable")
		}
	}
	return newUnaryJWT(secret, revoker)
}

func newUnaryJWT(secret string, revoker auth.TokenRevoker) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		if isHealthMethod(info.FullMethod) {
			return handler(ctx, req)
		}
		principalCtx, err := jwtPrincipalContext(ctx, secret, revoker)
		if err != nil {
			return nil, err
		}
		return handler(principalCtx, req)
	}
}

// NewUnaryJWTWithOptions 在 unary JWT 校验中增加 Issuer、Audience、Leeway 和可选撤销检查。
func NewUnaryJWTWithOptions(secret string, opts auth.TokenOptions, revoker auth.TokenRevoker) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		if isHealthMethod(info.FullMethod) {
			return handler(ctx, req)
		}
		principalCtx, err := jwtPrincipalContextWithOptions(ctx, secret, opts, revoker)
		if err != nil {
			return nil, err
		}
		return handler(principalCtx, req)
	}
}

// NewUnaryJWTWithKeyring 使用 kid 多密钥验签，支持平滑轮换和撤销检查。
func NewUnaryJWTWithKeyring(keys *auth.TokenKeyring, opts auth.TokenOptions, revoker auth.TokenRevoker) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		if isHealthMethod(info.FullMethod) {
			return handler(ctx, req)
		}
		principalCtx, err := jwtPrincipalContextWithParser(ctx, revoker, func(token string) (*auth.Claims, error) {
			return keys.ParseToken(token, opts)
		})
		if err != nil {
			return nil, err
		}
		return handler(principalCtx, req)
	}
}

func jwtPrincipalContext(ctx context.Context, secret string, revoker auth.TokenRevoker) (context.Context, error) {
	return jwtPrincipalContextWithOptions(ctx, secret, auth.TokenOptions{}, revoker)
}

func jwtPrincipalContextWithOptions(ctx context.Context, secret string, opts auth.TokenOptions, revoker auth.TokenRevoker) (context.Context, error) {
	return jwtPrincipalContextWithParser(ctx, revoker, func(token string) (*auth.Claims, error) {
		return auth.ParseTokenWithOptions(secret, token, opts)
	})
}

func jwtPrincipalContextWithParser(ctx context.Context, revoker auth.TokenRevoker, parse func(string) (*auth.Claims, error)) (context.Context, error) {
	md, ok := metadata.FromIncomingContext(ctx)
	if !ok {
		return nil, status.Error(codes.Unauthenticated, "missing metadata")
	}
	values := md.Get("authorization")
	if len(values) == 0 {
		return nil, status.Error(codes.Unauthenticated, "missing token")
	}
	scheme, token, ok := strings.Cut(values[0], " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") || strings.TrimSpace(token) == "" {
		return nil, status.Error(codes.Unauthenticated, "invalid token")
	}
	claims, err := parse(strings.TrimSpace(token))
	if err != nil {
		return nil, status.Error(codes.Unauthenticated, "invalid token")
	}
	if revoker != nil {
		if claims.ID == "" {
			return nil, status.Error(codes.Unauthenticated, "token ID required")
		}
		revoked, err := revoker.Revoked(ctx, claims.ID)
		if err != nil {
			return nil, status.Error(codes.Unavailable, "token revocation check failed")
		}
		if revoked {
			return nil, status.Error(codes.Unauthenticated, "token revoked")
		}
	}
	return auth.WithPrincipal(ctx, claims.Principal()), nil
}

// NewUnaryAPIKey 校验 metadata 中的 x-api-key 并写入统一 Principal，health 自动放行。
func NewUnaryAPIKey(authenticator auth.APIKeyAuthenticator) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		if isHealthMethod(info.FullMethod) {
			return handler(ctx, req)
		}
		if authenticator == nil {
			return nil, status.Error(codes.Unavailable, "API key authenticator unavailable")
		}
		principalCtx, err := apiKeyPrincipalContext(ctx, authenticator)
		if err != nil {
			return nil, err
		}
		return handler(principalCtx, req)
	}
}

func apiKeyPrincipalContext(ctx context.Context, authenticator auth.APIKeyAuthenticator) (context.Context, error) {
	if authenticator == nil {
		return nil, status.Error(codes.Unavailable, "API key authenticator unavailable")
	}
	md, _ := metadata.FromIncomingContext(ctx)
	values := md.Get("x-api-key")
	key := ""
	if len(values) > 0 {
		key = values[0]
	}
	principal, err := authenticator(ctx, key)
	if err != nil {
		if errors.Is(err, auth.ErrInvalidAPIKey) {
			return nil, status.Error(codes.Unauthenticated, "invalid API key")
		}
		return nil, status.Error(codes.Unavailable, "API key authentication failed")
	}
	if strings.TrimSpace(principal.UserID) == "" {
		return nil, status.Error(codes.Unauthenticated, "invalid API key")
	}
	return auth.WithPrincipal(ctx, principal), nil
}

// NewUnaryRequire 对除 health 外的全部 unary 方法执行相同授权策略。
func NewUnaryRequire(requirement auth.Requirement) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		if !isHealthMethod(info.FullMethod) {
			if err := auth.Check(ctx, requirement); err != nil {
				return nil, grpcAuthError(err)
			}
		}
		return handler(ctx, req)
	}
}

// NewUnaryMethodRequire 按完整方法名执行不同策略，例如 /order.v1.OrderService/CreateOrder。
// 未列出的方法不执行权限检查，认证要求由前面的 NewUnaryJWT 决定。
func NewUnaryMethodRequire(policies map[string]auth.Requirement) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		requirement, ok := policies[info.FullMethod]
		if ok && !isHealthMethod(info.FullMethod) {
			if err := auth.Check(ctx, requirement); err != nil {
				return nil, grpcAuthError(err)
			}
		}
		return handler(ctx, req)
	}
}

// NewUnaryRequireTenant 要求 unary 请求具有非空 TenantID，health 自动放行。
func NewUnaryRequireTenant() grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		if !isHealthMethod(info.FullMethod) {
			if err := auth.CheckTenant(ctx, ""); err != nil {
				return nil, grpcAuthError(err)
			}
		}
		return handler(ctx, req)
	}
}

func grpcAuthError(err error) error {
	e := errorsx.From(err)
	return status.Error(e.GRPCCode(), e.Msg)
}

func isHealthMethod(method string) bool {
	return method == "/grpc.health.v1.Health/Check" || method == "/grpc.health.v1.Health/Watch"
}
