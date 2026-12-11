package health_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rapidgo/rapidgo/health"
	"github.com/rapidgo/rapidgo/metrics"
)

func TestHealthMetrics(t *testing.T) {
	registry := metrics.New("test")
	h := health.New().WithMetrics(registry)
	h.Register("ok", health.CheckerFunc(func(context.Context) error { return nil }))
	h.Register("bad", health.CheckerFunc(func(context.Context) error { return errors.New("down") }))
	results := h.Check(context.Background())
	if results["ok"] != nil || results["bad"] == nil {
		t.Fatalf("results = %+v", results)
	}
	h.SetReady(false)
	rec := httptest.NewRecorder()
	registry.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := rec.Body.String()
	if !strings.Contains(body, `test_health_checks_total{name="ok",result="ok"} 1`) ||
		!strings.Contains(body, `test_health_checks_total{name="bad",result="error"} 1`) ||
		!strings.Contains(body, "test_health_ready 0") {
		t.Fatalf("health metrics missing:\n%s", body)
	}
}
