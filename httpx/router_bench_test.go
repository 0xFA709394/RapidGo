package httpx_test

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/httpx"
	"github.com/rapidgo/rapidgo/httpx/middleware"
)

// BenchmarkRouterFullStack 完整中间件链（recovery+requestid+accesslog+timeout）
// + 路由匹配 + JSON 响应的单请求开销。
func BenchmarkRouterFullStack(b *testing.B) {
	r := httpx.NewRouter()
	base := slog.New(slog.NewTextHandler(discardWriter{}, nil))
	r.Use(
		middleware.Recovery(base),
		middleware.RequestID(base),
		middleware.AccessLog(base),
		middleware.Timeout(5*time.Second),
	)
	api := r.Group("/api/v1")
	api.GET("/users/{id}", func(c *httpx.Ctx) error {
		return c.OK(map[string]any{"id": c.Param("id")})
	})

	req := httptest.NewRequest(http.MethodGet, "/api/v1/users/42", nil)
	w := httptest.NewRecorder()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		w.Body.Reset()
		r.ServeHTTP(w, req)
	}
}

// BenchmarkRouterRaw 仅路由匹配 + JSON 响应（无业务中间件）。
func BenchmarkRouterRaw(b *testing.B) {
	r := httpx.NewRouter()
	r.GET("/ping", func(c *httpx.Ctx) error { return c.OK("pong") })

	req := httptest.NewRequest(http.MethodGet, "/ping", nil)
	w := httptest.NewRecorder()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		w.Body.Reset()
		r.ServeHTTP(w, req)
	}
}

type discardWriter struct{}

func (discardWriter) Write(p []byte) (int, error) { return len(p), nil }
