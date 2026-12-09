package middleware

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/rapidgo/rapidgo/auth"
	"github.com/rapidgo/rapidgo/errorsx"
	"github.com/rapidgo/rapidgo/httpx"
)

// Claims 框架标准 JWT Claims，包含用户 ID、角色和权限。
type Claims = auth.Claims

type ctxKeyClaims struct{}

// JWT 校验 Authorization: Bearer <token>，通过后将 Claims 注入 context。
func JWT(secret string) httpx.Middleware {
	return jwtWithRevoker(secret, nil)
}

// JWTWithRevoker 在 JWT 校验后检查 JTI 撤销状态，撤销存储故障返回 503。
func JWTWithRevoker(secret string, revoker auth.TokenRevoker) httpx.Middleware {
	if revoker == nil {
		return func(http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_ = httpx.WriteEnvelope(w, http.StatusServiceUnavailable, errorsx.CodeUnavailable, "token revoker unavailable", nil, nil)
			})
		}
	}
	return jwtWithTokenExtractor(secret, revoker, bearerToken)
}

func jwtWithRevoker(secret string, revoker auth.TokenRevoker) httpx.Middleware {
	return jwtWithTokenExtractor(secret, revoker, bearerToken)
}

// JWTWithOptions 在 Bearer JWT 校验中增加 Issuer、Audience、Leeway 和可选撤销检查。
func JWTWithOptions(secret string, opts auth.TokenOptions, revoker auth.TokenRevoker) httpx.Middleware {
	return jwtWithTokenOptions(secret, opts, revoker, bearerToken)
}

func jwtWithTokenExtractor(secret string, revoker auth.TokenRevoker, extract func(*http.Request) string) httpx.Middleware {
	return jwtWithTokenOptions(secret, auth.TokenOptions{}, revoker, extract)
}

// JWTWithKeyring 使用 kid 多密钥验签，支持新旧密钥平滑轮换及撤销检查。
func JWTWithKeyring(keys *auth.TokenKeyring, opts auth.TokenOptions, revoker auth.TokenRevoker) httpx.Middleware {
	return jwtWithParser(func(token string) (*Claims, error) {
		return keys.ParseToken(token, opts)
	}, revoker, bearerToken)
}

func jwtWithTokenOptions(secret string, opts auth.TokenOptions, revoker auth.TokenRevoker, extract func(*http.Request) string) httpx.Middleware {
	return jwtWithParser(func(token string) (*Claims, error) {
		return auth.ParseTokenWithOptions(secret, token, opts)
	}, revoker, extract)
}

func jwtWithParser(parse func(string) (*Claims, error), revoker auth.TokenRevoker, extract func(*http.Request) string) httpx.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			token := extract(r)
			if token == "" {
				_ = httpx.WriteEnvelope(w, http.StatusUnauthorized,
					errorsx.CodeUnauthorized, "missing token", nil, nil)
				return
			}
			claims, err := parse(token)
			if err != nil {
				_ = httpx.WriteEnvelope(w, http.StatusUnauthorized,
					errorsx.CodeUnauthorized, "invalid token", nil, nil)
				return
			}
			if revoker != nil {
				if claims.ID == "" {
					_ = httpx.WriteEnvelope(w, http.StatusUnauthorized, errorsx.CodeUnauthorized, "token ID required", nil, nil)
					return
				}
				revoked, err := revoker.Revoked(r.Context(), claims.ID)
				if err != nil {
					_ = httpx.WriteEnvelope(w, http.StatusServiceUnavailable, errorsx.CodeUnavailable, "token revocation check failed", nil, nil)
					return
				}
				if revoked {
					_ = httpx.WriteEnvelope(w, http.StatusUnauthorized, errorsx.CodeUnauthorized, "token revoked", nil, nil)
					return
				}
			}
			next.ServeHTTP(w, r.WithContext(WithClaims(r.Context(), claims)))
		})
	}
}

// WithClaims 将 Claims 存入 context。
func WithClaims(ctx context.Context, claims *Claims) context.Context {
	ctx = context.WithValue(ctx, ctxKeyClaims{}, claims)
	if claims == nil {
		return ctx
	}
	return auth.WithPrincipal(ctx, claims.Principal())
}

// ClaimsFrom 取 context 中的 Claims；不存在返回 nil。
func ClaimsFrom(ctx context.Context) *Claims {
	if c, ok := ctx.Value(ctxKeyClaims{}).(*Claims); ok {
		return c
	}
	return nil
}

// UserIDFrom 取 context 中的用户 ID。
func UserIDFrom(ctx context.Context) string {
	if c := ClaimsFrom(ctx); c != nil {
		return c.UserID
	}
	return ""
}

// SignToken 为用户签发 HS256 JWT（登录接口使用）。
func SignToken(secret, issuer, userID string, ttl time.Duration) (string, error) {
	return auth.SignToken(secret, auth.NewClaims(issuer, userID, nil, nil, ttl))
}

// RevokeCurrentToken 按当前 Claims 的 JTI 和剩余有效期注销 Token，供 logout 路由调用。
func RevokeCurrentToken(ctx context.Context, revoker auth.TokenRevoker) error {
	if revoker == nil {
		return errorsx.New(errorsx.CodeUnavailable, "token revoker unavailable")
	}
	claims := ClaimsFrom(ctx)
	if claims == nil || claims.ID == "" {
		return auth.ErrInvalidTokenID
	}
	if claims.ExpiresAt == nil || time.Until(claims.ExpiresAt.Time) <= 0 {
		return errorsx.New(errorsx.CodeUnauthorized, "token already expired")
	}
	return revoker.Revoke(ctx, claims.ID, time.Until(claims.ExpiresAt.Time))
}

func bearerToken(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if h == "" {
		return ""
	}
	parts := strings.SplitN(h, " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return ""
	}
	return strings.TrimSpace(parts[1])
}
