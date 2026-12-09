package middleware

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/rapidgo/rapidgo/httpx"
)

// SecurityOptions 配置浏览器安全响应头。零值保持原有 SecurityHeaders 行为。
type SecurityOptions struct {
	ContentSecurityPolicy string
	FrameOptions          string
	ReferrerPolicy        string
	PermissionsPolicy     string
	HSTS                  bool
	HSTSMaxAge            time.Duration
	IncludeSubDomains     bool
	Preload               bool
}

// SecurityHeaders 设置基础安全响应头（防 MIME 嗅探、防嵌入框架、引用策略）。
func SecurityHeaders() httpx.Middleware {
	return SecurityHeadersWithOptions(SecurityOptions{})
}

// SecurityHeadersWithOptions 在基础头上增加可选 CSP、Permissions-Policy 和 HSTS。
func SecurityHeadersWithOptions(opts SecurityOptions) httpx.Middleware {
	if opts.FrameOptions == "" {
		opts.FrameOptions = "DENY"
	}
	if opts.ReferrerPolicy == "" {
		opts.ReferrerPolicy = "strict-origin-when-cross-origin"
	}
	if opts.HSTSMaxAge <= 0 {
		opts.HSTSMaxAge = 365 * 24 * time.Hour
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			h := w.Header()
			h.Set("X-Content-Type-Options", "nosniff")
			h.Set("X-Frame-Options", opts.FrameOptions)
			h.Set("Referrer-Policy", opts.ReferrerPolicy)
			h.Set("X-XSS-Protection", "0")
			if validHeaderValue(opts.ContentSecurityPolicy) {
				h.Set("Content-Security-Policy", opts.ContentSecurityPolicy)
			}
			if validHeaderValue(opts.PermissionsPolicy) {
				h.Set("Permissions-Policy", opts.PermissionsPolicy)
			}
			if opts.HSTS {
				value := "max-age=" + strconv.FormatInt(int64(opts.HSTSMaxAge/time.Second), 10)
				if opts.IncludeSubDomains {
					value += "; includeSubDomains"
				}
				if opts.Preload {
					value += "; preload"
				}
				h.Set("Strict-Transport-Security", value)
			}
			next.ServeHTTP(w, r)
		})
	}
}

func validHeaderValue(value string) bool {
	return value != "" && !strings.ContainsAny(value, "\r\n")
}
