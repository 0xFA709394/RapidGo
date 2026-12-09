package middleware

import (
	"errors"
	"net/http"

	"github.com/rapidgo/rapidgo/bulkhead"
	"github.com/rapidgo/rapidgo/errorsx"
	"github.com/rapidgo/rapidgo/httpx"
)

// Bulkhead 限制路由或分组的并发执行数，名额及等待队列满时返回 HTTP 503。
func Bulkhead(limiter *bulkhead.Limiter) httpx.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if limiter == nil {
				_ = httpx.WriteEnvelope(w, http.StatusServiceUnavailable, errorsx.CodeUnavailable, "bulkhead unavailable", nil, nil)
				return
			}
			release, err := limiter.Acquire(r.Context())
			if err != nil {
				if errors.Is(err, bulkhead.ErrFull) {
					_ = httpx.WriteEnvelope(w, http.StatusServiceUnavailable, errorsx.CodeUnavailable, "server busy", nil, nil)
				}
				return
			}
			defer release()
			next.ServeHTTP(w, r)
		})
	}
}
