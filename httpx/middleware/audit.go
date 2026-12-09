package middleware

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/rapidgo/rapidgo/auth"
	"github.com/rapidgo/rapidgo/httpx"
)

// AuditEntry 是一次业务操作的安全审计事件，不包含请求体和查询参数。
type AuditEntry struct {
	Time       time.Time `json:"time"`
	UserID     string    `json:"user_id,omitempty"`
	TenantID   string    `json:"tenant_id,omitempty"`
	Roles      []string  `json:"roles,omitempty"`
	Method     string    `json:"method"`
	Path       string    `json:"path"`
	Status     int       `json:"status"`
	DurationMS int64     `json:"duration_ms"`
	ClientIP   string    `json:"client_ip"`
	RequestID  string    `json:"request_id,omitempty"`
}

// AuditSink 消费审计事件，可写日志、数据库或外部审计系统。实现应快速返回并自行处理错误。
type AuditSink func(ctx context.Context, entry AuditEntry)

// Audit 对指定方法记录审计事件，默认 POST、PUT、PATCH、DELETE。
// 需要操作者身份时应放在 JWT/API Key 之后、业务权限检查之前。
func Audit(sink AuditSink, methods ...string) httpx.Middleware {
	allowed := map[string]bool{}
	if len(methods) == 0 {
		methods = []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete}
	}
	for _, method := range methods {
		allowed[strings.ToUpper(method)] = true
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if sink == nil || !allowed[r.Method] {
				next.ServeHTTP(w, r)
				return
			}
			started := time.Now()
			writer := &statusWriter{ResponseWriter: w, status: http.StatusOK}
			defer func() {
				if recovered := recover(); recovered != nil {
					writer.status = http.StatusInternalServerError
					writeAudit(r, writer.status, started, sink)
					panic(recovered)
				}
				writeAudit(r, writer.status, started, sink)
			}()
			next.ServeHTTP(writer, r)
		})
	}
}

// AuditLog 将审计事件写入结构化日志。
func AuditLog(log *slog.Logger, methods ...string) httpx.Middleware {
	if log == nil {
		log = slog.Default()
	}
	return Audit(func(ctx context.Context, entry AuditEntry) {
		log.InfoContext(ctx, "audit",
			"user_id", entry.UserID,
			"tenant_id", entry.TenantID,
			"roles", entry.Roles,
			"method", entry.Method,
			"path", entry.Path,
			"status", entry.Status,
			"duration_ms", entry.DurationMS,
			"client_ip", entry.ClientIP,
			"request_id", entry.RequestID,
		)
	}, methods...)
}

func writeAudit(r *http.Request, status int, started time.Time, sink AuditSink) {
	principal, _ := auth.PrincipalFrom(r.Context())
	path := r.Pattern
	if path == "" {
		path = r.URL.Path
	}
	sink(r.Context(), AuditEntry{
		Time:       started.UTC(),
		UserID:     principal.UserID,
		TenantID:   principal.TenantID,
		Roles:      append([]string(nil), principal.Roles...),
		Method:     r.Method,
		Path:       path,
		Status:     status,
		DurationMS: time.Since(started).Milliseconds(),
		ClientIP:   ClientIP(r),
		RequestID:  httpx.RequestIDFrom(r.Context()),
	})
}
