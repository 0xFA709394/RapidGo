package middleware

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/time/rate"

	"github.com/rapidgo/rapidgo/auth"
	"github.com/rapidgo/rapidgo/errorsx"
	"github.com/rapidgo/rapidgo/httpx"
)

// JWTWithClaims 自定义 Claims 版 JWT 中间件：业务扩展字段场景使用。
// claimsFactory 返回空的 Claims 实例（用于反序列化载体），
// 解析成功后经 WithTypedClaims 存入 context，用 ClaimsFromT 取回。
func JWTWithClaims(secret string, claimsFactory func() jwt.Claims) httpx.Middleware {
	key := []byte(secret)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			token := bearerToken(r)
			if token == "" {
				_ = httpx.WriteEnvelope(w, http.StatusUnauthorized,
					errorsx.CodeUnauthorized, "missing token", nil, nil)
				return
			}
			claims := claimsFactory()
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
			ctx := withTypedClaims(r.Context(), claims)
			if provider, ok := claims.(auth.PrincipalProvider); ok {
				ctx = auth.WithPrincipal(ctx, provider.Principal())
			}
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

type ctxKeyTypedClaims struct{}

func withTypedClaims(ctx context.Context, claims jwt.Claims) context.Context {
	return context.WithValue(ctx, ctxKeyTypedClaims{}, claims)
}

// ClaimsFromT 取 context 中的自定义 Claims（T 须与 claimsFactory 类型一致）。
func ClaimsFromT[T jwt.Claims](ctx context.Context) (T, bool) {
	if c, ok := ctx.Value(ctxKeyTypedClaims{}).(T); ok {
		return c, true
	}
	var zero T
	return zero, false
}

// ---- 按客户端 IP 限流 ----

// RateLimitPerIP 按客户端 IP 的令牌桶限流（内存实现，超限返回 42900）。
// 空闲条目定期清理，防止内存膨胀。
func RateLimitPerIP(r rate.Limit, burst int, idleTTL time.Duration) httpx.Middleware {
	if idleTTL <= 0 {
		idleTTL = 10 * time.Minute
	}
	type entry struct {
		lim    *rate.Limiter
		loaded time.Time
	}
	var (
		mu    sync.Mutex
		items = map[string]*entry{}
	)
	go func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for range ticker.C {
			now := time.Now()
			mu.Lock()
			for ip, e := range items {
				if now.Sub(e.loaded) > idleTTL {
					delete(items, ip)
				}
			}
			mu.Unlock()
		}
	}()
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			ip := ClientIP(req)
			mu.Lock()
			e, ok := items[ip]
			if !ok {
				e = &entry{lim: rate.NewLimiter(r, burst), loaded: time.Now()}
				items[ip] = e
			}
			e.loaded = time.Now()
			mu.Unlock()
			if !e.lim.Allow() {
				_ = httpx.WriteEnvelope(w, http.StatusTooManyRequests,
					errorsx.CodeTooManyRequests, "too many requests", nil, nil)
				return
			}
			next.ServeHTTP(w, req)
		})
	}
}
