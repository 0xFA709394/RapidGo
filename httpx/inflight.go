package httpx

import (
	"net/http"

	"github.com/rapidgo/rapidgo/errorsx"
)

// InflightLimit 限制同时执行的请求数；超过上限立即返回 503 + Retry-After，
// 避免过载时排队耗尽内存/连接池。max<=0 表示不限制。
func InflightLimit(max int) Middleware {
	if max <= 0 {
		return func(next http.Handler) http.Handler { return next }
	}
	sem := make(chan struct{}, max)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
				next.ServeHTTP(w, r)
			default:
				w.Header().Set("Retry-After", "1")
				_ = WriteEnvelope(w, http.StatusServiceUnavailable, errorsx.CodeUnavailable,
					"server busy", nil, nil)
			}
		})
	}
}
