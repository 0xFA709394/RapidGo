package webhook

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rapidgo/rapidgo/metrics"
)

func TestWebhookMetrics(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	registry := metrics.New("test")
	sender, err := NewSender(SenderConfig{URL: srv.URL, Metrics: registry})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sender.SendJSON(context.Background(), map[string]string{"x": "1"}); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	registry.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := rec.Body.String()
	if !strings.Contains(body, `test_webhook_deliveries_total{result="ok"} 1`) ||
		!strings.Contains(body, "test_webhook_delivery_duration_seconds_count 1") ||
		!strings.Contains(body, "test_webhook_attempts_count 1") {
		t.Fatalf("webhook metrics missing:\n%s", body)
	}
}
