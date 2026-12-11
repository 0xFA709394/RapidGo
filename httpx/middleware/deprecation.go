package middleware

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/rapidgo/rapidgo/errorsx"
	"github.com/rapidgo/rapidgo/httpx"
)

// DeprecationOptions 配置 API 弃用响应。
type DeprecationOptions struct {
	Version string // 可选，写入 X-API-Version
	// DeprecatedAt 为零时发送 Deprecation: true；否则发送 @<unix>。
	DeprecatedAt time.Time
	Sunset       time.Time // 可选，RFC 8594 Sunset 头
	Link         string    // 可选，弃用说明文档地址，写入 Link: <...>; rel="deprecation"
	Message      string    // 到达 Sunset 后拒绝时的业务提示

	// RejectAfterSunset 为 true 且当前时间晚于 Sunset 时，直接返回 410。
	RejectAfterSunset bool

	// Now 用于确定性测试；生产环境留空。
	Now func() time.Time
}

// Deprecated 标记一组 API 已弃用：设置 Deprecation/Sunset/Link 头，
// 可选在 Sunset 之后以 410 Gone 拒绝请求。
func Deprecated(opts DeprecationOptions) httpx.Middleware {
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	message := strings.TrimSpace(opts.Message)
	if message == "" {
		message = "API version is no longer available"
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			header := w.Header()
			if opts.DeprecatedAt.IsZero() {
				header.Set("Deprecation", "true")
			} else {
				header.Set("Deprecation", "@"+strconv.FormatInt(opts.DeprecatedAt.Unix(), 10))
			}
			if !opts.Sunset.IsZero() {
				header.Set("Sunset", opts.Sunset.UTC().Format(http.TimeFormat))
			}
			if link := sanitizeHeaderValue(opts.Link); link != "" {
				header.Set("Link", "<"+link+`>; rel="deprecation"`)
			}
			if opts.Version != "" {
				header.Set("X-API-Version", sanitizeHeaderValue(opts.Version))
			}
			if opts.RejectAfterSunset && !opts.Sunset.IsZero() && now().After(opts.Sunset) {
				_ = httpx.WriteEnvelope(w, http.StatusGone, errorsx.CodeGone, message, nil, nil)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func sanitizeHeaderValue(value string) string {
	value = strings.TrimSpace(value)
	if strings.ContainsAny(value, "\r\n\x00") {
		return ""
	}
	return value
}
