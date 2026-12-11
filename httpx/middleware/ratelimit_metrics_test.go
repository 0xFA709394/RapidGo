package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rapidgo/rapidgo/metrics"
	"github.com/rapidgo/rapidgo/ratelimit"
)

func TestLocalRateLimitMetric(t *testing.T) {
	registry := metrics.New("test")
	handler := RateLimitWithMetrics(ratelimit.Limit(0), 0, registry)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d", rec.Code)
	}
	metricsRec := httptest.NewRecorder()
	registry.Handler().ServeHTTP(metricsRec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if !strings.Contains(metricsRec.Body.String(), `test_rate_limit_rejections_total{reason="limit",scope="local"} 1`) {
		t.Fatalf("rate limit metric missing:\n%s", metricsRec.Body.String())
	}
}
