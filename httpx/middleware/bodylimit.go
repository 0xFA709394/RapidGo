package middleware

import (
	"net/http"

	"github.com/rapidgo/rapidgo/errorsx"
	"github.com/rapidgo/rapidgo/httpx"
)

// BodyLimit 限制请求体字节数。Content-Length 超限时立即返回 413；
// 对分块传输使用 http.MaxBytesReader，读取超限时由 Bind 等读取方转换为 413。
// maxBytes<=0 表示不限制。
func BodyLimit(maxBytes int64) httpx.Middleware {
	return func(next http.Handler) http.Handler {
		if maxBytes <= 0 {
			return next
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.ContentLength > maxBytes {
				_ = httpx.WriteEnvelope(w, http.StatusRequestEntityTooLarge, errorsx.CodePayloadTooLarge,
					"request body too large", nil, nil)
				return
			}
			if r.Body != nil {
				r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
			}
			next.ServeHTTP(w, r)
		})
	}
}
