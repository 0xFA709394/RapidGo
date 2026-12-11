package middleware

import (
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/rapidgo/rapidgo/uuid"

	"github.com/rapidgo/rapidgo/httpx"
	"github.com/rapidgo/rapidgo/logx"
)

// RequestID 提取或生成请求 ID：写入响应头与 context，
// 并将带 req_id 的 logger 注入 context 供下游使用。
// 上游 ID 最多 128 个字母、数字、点、下划线或连字符，非法值替换为 UUID。
func RequestID(base *slog.Logger) httpx.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			id := r.Header.Get("X-Request-ID")
			if !validRequestID(id) {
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

func validRequestID(id string) bool {
	if len(id) == 0 || len(id) > 128 {
		return false
	}
	for _, char := range id {
		if char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' ||
			char == '.' || char == '_' || char == '-' {
			continue
		}
		return false
	}
	return true
}

// AccessLogOptions 配置访问日志。TrustProxy 仅在直接上游会清洗并覆盖代理头时开启。
type AccessLogOptions struct {
	TrustProxy bool
}

// AccessLog 输出访问日志，保留历史信任代理头行为。新部署建议使用 AccessLogWithOptions。
func AccessLog(log *slog.Logger) httpx.Middleware {
	return AccessLogWithOptions(log, AccessLogOptions{TrustProxy: true})
}

// AccessLogWithOptions 输出客户端 IP、方法、路径、状态和耗时，可显式设置代理信任。
func AccessLogWithOptions(log *slog.Logger, opts AccessLogOptions) httpx.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
			next.ServeHTTP(sw, r)
			l := logx.FromContext(r.Context())
			l.Info("access",
				"client_ip", ClientIPFrom(r, opts.TrustProxy),
				"method", r.Method,
				"path", r.URL.Path,
				"status", sw.status,
				"cost_ms", time.Since(start).Milliseconds(),
			)
		})
	}
}

// ClientIP 按历史兼容行为优先代理头提取客户端 IP。
// 新代码需要明确信任边界时使用 ClientIPFrom；直连不可信环境应传 trustProxy=false。
func ClientIP(r *http.Request) string {
	return ClientIPFrom(r, true)
}

// ClientIPFrom 提取客户端 IP。trustProxy=true 时优先 X-Forwarded-For / X-Real-IP，
// false 时完全忽略代理头并仅使用 RemoteAddr，防止客户端伪造限流身份。
func ClientIPFrom(r *http.Request, trustProxy bool) string {
	if trustProxy {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			if i := strings.IndexByte(xff, ','); i > 0 {
				return strings.TrimSpace(xff[:i])
			}
			return strings.TrimSpace(xff)
		}
		if xri := r.Header.Get("X-Real-IP"); xri != "" {
			return strings.TrimSpace(xri)
		}
	}
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}

// CORS 跨域中间件；allowOrigins 为空表示允许所有来源，保留原凭据和默认方法行为。
// 需要严格限制凭据、方法、请求头或 MaxAge 时使用 CORSWithOptions。
func CORS(allowOrigins []string) httpx.Middleware {
	return CORSWithOptions(CORSOptions{AllowOrigins: allowOrigins, AllowCredentials: true})
}
