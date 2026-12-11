package middleware

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/rapidgo/rapidgo/httpx"
)

// CORSOptions 配置 Origin 白名单、方法、请求头、凭据、暴露头和预检缓存。
type CORSOptions struct {
	AllowOrigins     []string
	AllowMethods     []string
	AllowHeaders     []string
	ExposeHeaders    []string
	AllowCredentials bool
	MaxAge           time.Duration
}

// CORSWithOptions 按白名单处理 CORS 和预检请求。AllowOrigins 为空时反射任意 Origin。
func CORSWithOptions(opts CORSOptions) httpx.Middleware {
	if len(opts.AllowMethods) == 0 {
		opts.AllowMethods = []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions}
	}
	if len(opts.AllowHeaders) == 0 {
		opts.AllowHeaders = []string{"Authorization", "Content-Type", "X-Request-ID"}
	}
	origins := make(map[string]bool, len(opts.AllowOrigins))
	allowAll := len(opts.AllowOrigins) == 0
	for _, origin := range opts.AllowOrigins {
		if origin == "*" {
			allowAll = true
			continue
		}
		origins[origin] = true
	}
	methods := map[string]bool{}
	for _, method := range opts.AllowMethods {
		methods[strings.ToUpper(method)] = true
	}
	headers := map[string]bool{}
	for _, header := range opts.AllowHeaders {
		headers[strings.ToLower(header)] = true
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			origin := r.Header.Get("Origin")
			allowedOrigin := origin != "" && (allowAll || origins[origin])
			preflight := r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != ""
			if origin != "" && !allowedOrigin {
				if preflight {
					w.WriteHeader(http.StatusForbidden)
					return
				}
				next.ServeHTTP(w, r)
				return
			}
			if preflight {
				if !methods[strings.ToUpper(r.Header.Get("Access-Control-Request-Method"))] || !corsHeadersAllowed(r.Header.Get("Access-Control-Request-Headers"), headers) {
					w.WriteHeader(http.StatusForbidden)
					return
				}
			}
			if allowedOrigin {
				h := w.Header()
				h.Set("Access-Control-Allow-Origin", origin)
				addVary(h, "Origin")
				h.Set("Access-Control-Allow-Methods", strings.Join(opts.AllowMethods, ","))
				h.Set("Access-Control-Allow-Headers", strings.Join(opts.AllowHeaders, ","))
				if len(opts.ExposeHeaders) > 0 {
					h.Set("Access-Control-Expose-Headers", strings.Join(opts.ExposeHeaders, ","))
				}
				if opts.AllowCredentials {
					h.Set("Access-Control-Allow-Credentials", "true")
				}
				if opts.MaxAge > 0 {
					h.Set("Access-Control-Max-Age", strconv.FormatInt(int64(opts.MaxAge/time.Second), 10))
				}
			}
			addVary(w.Header(), "Access-Control-Request-Method")
			addVary(w.Header(), "Access-Control-Request-Headers")
			if preflight {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func corsHeadersAllowed(requested string, allowed map[string]bool) bool {
	for _, header := range strings.Split(requested, ",") {
		header = strings.TrimSpace(strings.ToLower(header))
		if header != "" && !allowed[header] {
			return false
		}
	}
	return true
}
