package middleware

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/rapidgo/rapidgo/auth"
	"github.com/rapidgo/rapidgo/httpx"
	"github.com/rapidgo/rapidgo/logx"
	"github.com/rapidgo/rapidgo/metrics"
)

// SecurityEvent 是需要审计的安全相关拒绝事件，不包含请求体和敏感 Header。
type SecurityEvent struct {
	Time      time.Time `json:"time"`
	Reason    string    `json:"reason"`
	UserID    string    `json:"user_id,omitempty"`
	TenantID  string    `json:"tenant_id,omitempty"`
	Method    string    `json:"method"`
	Path      string    `json:"path"`
	Status    int       `json:"status"`
	ClientIP  string    `json:"client_ip"`
	RequestID string    `json:"request_id,omitempty"`
}

// SecurityEventSink 消费安全事件，应快速返回并自行处理错误/异步落库。
type SecurityEventSink func(ctx context.Context, event SecurityEvent)

// SecurityEventOptions 配置安全事件中间件。零值监听 401/403/429/413。
type SecurityEventOptions struct {
	// Statuses 覆盖默认状态码到原因映射；为空使用默认。
	Statuses map[int]string
	// TrustProxy 仅在直接上游会清洗 X-Forwarded-For 时开启。
	TrustProxy bool
	// Metrics 非空时记录 http_security_events_total{protocol="http",reason}。
	Metrics *metrics.Metrics
}

// SecurityEvents 使用默认状态码集合记录安全拒绝事件。
func SecurityEvents(sink SecurityEventSink) httpx.Middleware {
	return SecurityEventsWithOptions(sink, SecurityEventOptions{})
}

// SecurityEventsWithOptions 记录 401/403/429/413 等安全相关响应；200/2xx/5xx 不记录。
func SecurityEventsWithOptions(sink SecurityEventSink, opts SecurityEventOptions) httpx.Middleware {
	statuses := opts.Statuses
	if len(statuses) == 0 {
		statuses = map[int]string{
			http.StatusUnauthorized:          "unauthorized",
			http.StatusForbidden:             "forbidden",
			http.StatusRequestEntityTooLarge: "payload_too_large",
			http.StatusTooManyRequests:       "rate_limited",
		}
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if sink == nil && opts.Metrics == nil {
				next.ServeHTTP(w, r)
				return
			}
			writer := &statusWriter{ResponseWriter: w, status: http.StatusOK}
			next.ServeHTTP(writer, r)
			reason, ok := statuses[writer.status]
			if !ok {
				return
			}
			if opts.Metrics != nil {
				opts.Metrics.RecordSecurityEvent("http", reason)
			}
			if sink == nil {
				return
			}
			principal, _ := auth.PrincipalFrom(r.Context())
			path := r.Pattern
			if path == "" {
				path = r.URL.Path
			}
			sink(r.Context(), SecurityEvent{
				Time:      time.Now().UTC(),
				Reason:    reason,
				UserID:    principal.UserID,
				TenantID:  principal.TenantID,
				Method:    r.Method,
				Path:      path,
				Status:    writer.status,
				ClientIP:  ClientIPFrom(r, opts.TrustProxy),
				RequestID: httpx.RequestIDFrom(r.Context()),
			})
		})
	}
}

// SecurityLog 将安全事件写入 WARN 级别结构化日志。
func SecurityLog(log *slog.Logger) httpx.Middleware {
	if log == nil {
		log = slog.Default()
	}
	log = logx.Component(log, "security")
	return SecurityEvents(func(ctx context.Context, event SecurityEvent) {
		log.WarnContext(ctx, "security event",
			"reason", event.Reason,
			"user_id", event.UserID,
			"tenant_id", event.TenantID,
			"method", event.Method,
			"path", event.Path,
			"status", event.Status,
			"client_ip", event.ClientIP,
			"request_id", event.RequestID,
		)
	})
}
