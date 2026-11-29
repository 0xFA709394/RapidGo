package middleware

import (
	"net/http"

	"github.com/rapidgo/rapidgo/httpx"
)

// SecurityHeaders 设置基础安全响应头（防 MIME 嗅探、防嵌入框架、引用策略）。
func SecurityHeaders() httpx.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			h := w.Header()
			h.Set("X-Content-Type-Options", "nosniff")
			h.Set("X-Frame-Options", "DENY")
			h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
			h.Set("X-XSS-Protection", "0") // 现代浏览器依赖 CSP，此头设为 0 为推荐值
			next.ServeHTTP(w, r)
		})
	}
}
