package middleware

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/rapidgo/rapidgo/errorsx"
	"github.com/rapidgo/rapidgo/httpx"
)

// Claims 框架标准 JWT Claims。业务可扩展自定义 Claims 类型并自行解析。
type Claims struct {
	UserID string `json:"uid"`
	jwt.RegisteredClaims
}

type ctxKeyClaims struct{}

// JWT 校验 Authorization: Bearer <token>，通过后将 Claims 注入 context。
func JWT(secret string) httpx.Middleware {
	key := []byte(secret)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			token := bearerToken(r)
			if token == "" {
				_ = httpx.WriteEnvelope(w, http.StatusUnauthorized,
					errorsx.CodeUnauthorized, "missing token", nil, nil)
				return
			}
			claims := &Claims{}
			parsed, err := jwt.ParseWithClaims(token, claims, func(t *jwt.Token) (any, error) {
				if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
					return nil, errorsx.New(errorsx.CodeUnauthorized, "unexpected signing method")
				}
				return key, nil
			})
			if err != nil || !parsed.Valid {
				_ = httpx.WriteEnvelope(w, http.StatusUnauthorized,
					errorsx.CodeUnauthorized, "invalid token", nil, nil)
				return
			}
			next.ServeHTTP(w, r.WithContext(WithClaims(r.Context(), claims)))
		})
	}
}

// WithClaims 将 Claims 存入 context。
func WithClaims(ctx context.Context, claims *Claims) context.Context {
	return context.WithValue(ctx, ctxKeyClaims{}, claims)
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
	now := time.Now()
	claims := Claims{
		UserID: userID,
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    issuer,
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(ttl)),
			Subject:   userID,
		},
	}
	return jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(secret))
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
