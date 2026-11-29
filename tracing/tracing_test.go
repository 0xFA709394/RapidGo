package tracing_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/rapidgo/rapidgo/config"
	"github.com/rapidgo/rapidgo/httpx"
	"github.com/rapidgo/rapidgo/tracing"
)

func TestInitDisabled(t *testing.T) {
	shutdown, err := tracing.Init(context.Background(), "test", config.Trace{Enabled: false})
	if err != nil {
		t.Fatal(err)
	}
	if shutdown == nil {
		t.Fatal("nil shutdown")
	}
	// 未启用时可直接执行（空操作）
	if err := shutdown(nil); err != nil {
		t.Fatalf("noop shutdown: %v", err)
	}
}

func TestHTTPMiddlewarePassthrough(t *testing.T) {
	// 未启用 OTel 时中间件应正常透传
	r := httpx.NewRouter()
	r.Use(tracing.HTTPMiddleware(nil))
	r.GET("/ping", func(c *httpx.Ctx) error { return c.OK("pong") })
	ts := httptest.NewServer(r)
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/ping")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("unexpected status: %d", resp.StatusCode)
	}
}
