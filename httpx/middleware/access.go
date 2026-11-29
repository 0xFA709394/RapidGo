package middleware

import (
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/rapidgo/rapidgo/httpx"
	"github.com/rapidgo/rapidgo/logx"
)

// RequestID 提取或生成请求 ID：写入响应头与 context，
// 并将带 req_id 的 logger 注入 context 供下游使用。
func RequestID(base *slog.Logger) httpx.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			id := r.Header.Get("X-Request-ID")
			if id == "" {
				id = uuid.NewString()
			}
			w.Header().Set("X-Request-ID", id)

			l := base
			if base == nil {
				l = slog.Default()
			}
			l = l.With("req_id", id)

			ctx := httpx.WithRequestID(r.Context(), id)
			ctx = logx.IntoContext(ctx, l)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// AccessLog 输出访问日志：客户端 IP、方法、路径、状态、耗时。
func AccessLog(log *slog.Logger) httpx.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
			next.ServeHTTP(sw, r)
			l := logx.FromContext(r.Context())
			l.Info("access",
				"client_ip", ClientIP(r),
				"method", r.Method,
				"path", r.URL.Path,
				"status", sw.status,
				"cost_ms", time.Since(start).Milliseconds(),
			)
		})
	}
}

// ClientIP 提取客户端真实 IP：优先代理头（X-Forwarded-For 取第一个 /
// X-Real-IP），回退 RemoteAddr。仅当接入层可信时启用代理头解析。
func ClientIP(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		if i := strings.IndexByte(xff, ','); i > 0 {
			return strings.TrimSpace(xff[:i])
		}
		return strings.TrimSpace(xff)
	}
	if xri := r.Header.Get("X-Real-IP"); xri != "" {
		return strings.TrimSpace(xri)
	}
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}

// CORS 跨域中间件；allowOrigins 为空表示允许所有来源。
func CORS(allowOrigins []string) httpx.Middleware {
	allowed := map[string]bool{}
	allowAll := len(allowOrigins) == 0
	for _, o := range allowOrigins {
		allowed[o] = true
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			origin := r.Header.Get("Origin")
			if origin != "" && (allowAll || allowed[origin]) {
				h := w.Header()
				h.Set("Access-Control-Allow-Origin", origin)
				h.Set("Vary", "Origin")
				h.Set("Access-Control-Allow-Credentials", "true")
				h.Set("Access-Control-Allow-Headers", "Authorization,Content-Type,X-Request-ID")
				h.Set("Access-Control-Allow-Methods", "GET,POST,PUT,PATCH,DELETE,OPTIONS")
			}
			if r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != "" {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
