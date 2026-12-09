package logx

import (
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
)

// Redacted 是敏感字段的统一替代文本。
const Redacted = "[REDACTED]"

// RedactLogger 在原 Logger Handler 外增加字段脱敏，保留原格式和输出。
func RedactLogger(logger *slog.Logger) *slog.Logger {
	if logger == nil {
		return nil
	}
	return slog.New(RedactingHandler(logger.Handler()))
}

// RedactingHandler 包装 slog.Handler，脱敏属性、嵌套 Group 和 URL 查询参数。
func RedactingHandler(handler slog.Handler) slog.Handler {
	return &redactingHandler{handler: handler}
}

type redactingHandler struct {
	handler slog.Handler
}

func (h *redactingHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.handler.Enabled(ctx, level)
}

func (h *redactingHandler) Handle(ctx context.Context, record slog.Record) error {
	clone := slog.NewRecord(record.Time, record.Level, record.Message, record.PC)
	record.Attrs(func(attr slog.Attr) bool {
		clone.AddAttrs(redactAttr(attr))
		return true
	})
	return h.handler.Handle(ctx, clone)
}

func (h *redactingHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	redacted := make([]slog.Attr, 0, len(attrs))
	for _, attr := range attrs {
		redacted = append(redacted, redactAttr(attr))
	}
	return &redactingHandler{handler: h.handler.WithAttrs(redacted)}
}

func (h *redactingHandler) WithGroup(name string) slog.Handler {
	return &redactingHandler{handler: h.handler.WithGroup(name)}
}

func redactAttr(attr slog.Attr) slog.Attr {
	if IsSensitiveKey(attr.Key) {
		return slog.String(attr.Key, Redacted)
	}
	if isURLKey(attr.Key) && attr.Value.Kind() == slog.KindString {
		return slog.String(attr.Key, RedactURL(attr.Value.String()))
	}
	attr.Value = redactValue(attr.Value)
	return attr
}

func redactValue(value slog.Value) slog.Value {
	value = value.Resolve()
	if value.Kind() != slog.KindGroup {
		return value
	}
	attrs := value.Group()
	redacted := make([]slog.Attr, 0, len(attrs))
	for _, attr := range attrs {
		redacted = append(redacted, redactAttr(attr))
	}
	return slog.GroupValue(redacted...)
}

// IsSensitiveKey 按规范化字段名识别密码、Token、Secret、Cookie 等敏感属性。
func IsSensitiveKey(key string) bool {
	normalized := strings.ToLower(key)
	normalized = strings.NewReplacer("_", "", "-", "", ".", "", " ", "").Replace(normalized)
	switch normalized {
	case "password", "passwordhash", "passwd", "oldpassword", "newpassword",
		"secret", "secretkey", "clientsecret", "token", "accesstoken", "refreshtoken",
		"jwt", "authorization", "apikey", "credential", "credentials", "cookie", "setcookie",
		"session", "sessionid", "cardnumber", "cvv", "cvc":
		return true
	default:
		return false
	}
}

func isURLKey(key string) bool {
	switch strings.ToLower(key) {
	case "url", "uri", "request_url", "request_uri", "callback_url", "webhook_url":
		return true
	default:
		return false
	}
}

// RedactURL 将 URL 中敏感查询参数的值替换为 Redacted，其他路径和参数保持不变。
func RedactURL(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil {
		return "[INVALID_URL]"
	}
	query := parsed.Query()
	for key, values := range query {
		if IsSensitiveKey(key) {
			for i := range values {
				values[i] = Redacted
			}
			query[key] = values
		}
	}
	parsed.RawQuery = query.Encode()
	return parsed.String()
}

// RedactHeader 返回脱敏后的 Header 副本，不修改原对象。
func RedactHeader(header http.Header) http.Header {
	clone := header.Clone()
	for key, values := range clone {
		if IsSensitiveKey(key) {
			for i := range values {
				values[i] = Redacted
			}
			clone[key] = values
		}
	}
	return clone
}
