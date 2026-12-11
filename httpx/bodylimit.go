package httpx

import (
	"net/http"

	"github.com/rapidgo/rapidgo/errorsx"
)

// BodyLimit 限制请求体字节数。Content-Length 超限时立即返回 413；
// 对分块传输使用 http.MaxBytesReader，读取方（如 Bind）负责把超限错误转换为 413。
// maxBytes<=0 表示不限制。
func BodyLimit(maxBytes int64) Middleware {
	if maxBytes <= 0 {
		return func(next http.Handler) http.Handler { return next }
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.ContentLength > maxBytes {
				_ = WriteEnvelope(w, http.StatusRequestEntityTooLarge, errorsx.CodePayloadTooLarge,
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
