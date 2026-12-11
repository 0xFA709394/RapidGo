package middleware

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/rapidgo/rapidgo/jwt"
	"github.com/rapidgo/rapidgo/ratelimit"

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

// PerIPRateLimitOptions 配置按 IP 的内存令牌桶限流。
// TrustProxy 仅在可信接入层会清洗并覆盖代理头时开启，直连环境应保持 false。
type PerIPRateLimitOptions struct {
	Rate       ratelimit.Limit
	Burst      int
	IdleTTL    time.Duration
	TrustProxy bool
}

// RateLimitPerIP 按客户端 IP 的令牌桶限流，保留历史信任代理头行为。
// 新部署建议通过 RateLimitPerIPWithOptions 显式设置代理信任边界。
func RateLimitPerIP(r ratelimit.Limit, burst int, idleTTL time.Duration) httpx.Middleware {
	return rateLimitPerIP(r, burst, idleTTL, true)
}

// RateLimitPerIPWithOptions 按配置执行 IP 限流，默认忽略代理头并使用 RemoteAddr。
func RateLimitPerIPWithOptions(opts PerIPRateLimitOptions) httpx.Middleware {
	return rateLimitPerIP(opts.Rate, opts.Burst, opts.IdleTTL, opts.TrustProxy)
}

// rateLimitPerIP 在请求时惰性清理空闲条目，不需要常驻清理 goroutine。
func rateLimitPerIP(r ratelimit.Limit, burst int, idleTTL time.Duration, trustProxy bool) httpx.Middleware {
	if idleTTL <= 0 {
		idleTTL = 10 * time.Minute
	}
	type entry struct {
		lim    *ratelimit.Limiter
		loaded time.Time
	}
	cleanupInterval := time.Minute
	if idleTTL < cleanupInterval {
		cleanupInterval = idleTTL
	}
	var (
		mu          sync.Mutex
		items       = map[string]*entry{}
		lastCleanup time.Time
	)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			ip := ClientIPFrom(req, trustProxy)
			mu.Lock()
			now := time.Now()
			if lastCleanup.IsZero() {
				lastCleanup = now
			} else if now.Sub(lastCleanup) >= cleanupInterval {
				for key, item := range items {
					if now.Sub(item.loaded) > idleTTL {
						delete(items, key)
					}
				}
				lastCleanup = now
			}
			e, ok := items[ip]
			if !ok {
				e = &entry{lim: ratelimit.NewLimiter(r, burst), loaded: time.Now()}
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
