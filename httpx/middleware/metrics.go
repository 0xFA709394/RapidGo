package middleware

import (
	"net/http"
	"strconv"
	"time"

	"github.com/rapidgo/rapidgo/httpx"
	"github.com/rapidgo/rapidgo/metrics"
)

// Metrics HTTP 指标中间件：按「方法 + 路由模式 + 状态码」计数并记录延迟。
// 路由标签取 ServeMux 匹配的模式模板（如 GET /api/v1/users/{id}），
// 天然低基数；未匹配请求记为 unmatched。m 为 nil 时跳过采集。
func Metrics(m *metrics.Metrics) httpx.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if m == nil {
				next.ServeHTTP(w, r)
				return
			}
			start := time.Now()
			sw := &statusWriter{ResponseWriter: w, status: 200}
			m.HTTPInflightInc()
			defer m.HTTPInflightDec()
			next.ServeHTTP(sw, r)
			route := r.Pattern // Go 1.23+ ServeMux 填充匹配模板
			m.RecordHTTP(r.Method, route, strconv.Itoa(sw.status), time.Since(start))
			m.RecordHTTPBytes(route, r.ContentLength, sw.bytes)
		})
	}
}
