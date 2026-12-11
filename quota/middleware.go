package quota

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/rapidgo/rapidgo/auth"
	"github.com/rapidgo/rapidgo/errorsx"
	"github.com/rapidgo/rapidgo/httpx"
	"github.com/rapidgo/rapidgo/httpx/middleware"
)

// MiddlewareOptions 配置配额 HTTP 中间件。
type MiddlewareOptions struct {
	Manager *Manager
	Limit   int64
	Period  Period
	Cost    int64 // 默认 1

	// KeyFunc 返回配额主体；默认用户 ID，未认证时使用客户端 IP。
	KeyFunc func(*http.Request) string
	// FailOpen 为 true 时存储故障放行；默认拒绝并返回 503。
	FailOpen bool
}

// Middleware 扣减配额并写入 X-Quota-* 响应头；超限返回 429。
func Middleware(opts MiddlewareOptions) httpx.Middleware {
	if opts.Cost <= 0 {
		opts.Cost = 1
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if opts.Manager == nil {
				_ = httpx.WriteEnvelope(w, http.StatusServiceUnavailable, errorsx.CodeUnavailable,
					"quota manager not configured", nil, nil)
				return
			}
			key := ""
			if opts.KeyFunc != nil {
				key = opts.KeyFunc(r)
			} else {
				if principal, ok := auth.PrincipalFrom(r.Context()); ok && principal.UserID != "" {
					key = principal.UserID
				} else {
					key = middleware.ClientIP(r)
				}
			}
			if strings.TrimSpace(key) == "" {
				key = "anonymous"
			}
			decision, err := opts.Manager.Take(r.Context(), key, opts.Limit, opts.Period, opts.Cost)
			if err != nil {
				if opts.FailOpen {
					next.ServeHTTP(w, r)
					return
				}
				_ = httpx.WriteEnvelope(w, http.StatusServiceUnavailable, errorsx.CodeUnavailable,
					"quota service unavailable", nil, nil)
				return
			}
			writeQuotaHeaders(w, decision)
			if !decision.Allowed {
				retry := int64(time.Until(decision.ResetAt).Seconds())
				if retry < 1 {
					retry = 1
				}
				w.Header().Set("Retry-After", strconv.FormatInt(retry, 10))
				_ = httpx.WriteEnvelope(w, http.StatusTooManyRequests, errorsx.CodeTooManyRequests,
					fmt.Sprintf("quota exceeded (limit %d per %s)", decision.Limit, opts.Period), nil, nil)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func writeQuotaHeaders(w http.ResponseWriter, decision Decision) {
	w.Header().Set("X-Quota-Limit", strconv.FormatInt(decision.Limit, 10))
	w.Header().Set("X-Quota-Remaining", strconv.FormatInt(decision.Remaining, 10))
	w.Header().Set("X-Quota-Reset", decision.ResetAt.UTC().Format(time.RFC3339))
	w.Header().Set("X-Quota-Used", strconv.FormatInt(decision.Used, 10))
}
