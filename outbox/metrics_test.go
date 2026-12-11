package outbox

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rapidgo/rapidgo/metrics"
	"github.com/rapidgo/rapidgo/mq"
)

func TestOutboxMetrics(t *testing.T) {
	r, db := newTestRelay(t, mq.NewMemoryBus(nil), Options{})
	registry := metrics.New("test")
	r.WithMetrics(registry)
	enqueue(t, r, db, mq.Message{Topic: "orders", Value: []byte("x")})
	r.recordStats(context.Background())
	rec := httptest.NewRecorder()
	registry.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := rec.Body.String()
	if !strings.Contains(body, `test_outbox_events{state="pending"} 1`) {
		t.Fatalf("pending metric missing:\n%s", body)
	}
	if _, err := r.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	r.recordStats(context.Background())
	rec = httptest.NewRecorder()
	registry.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body = rec.Body.String()
	if !strings.Contains(body, `test_outbox_events{state="pending"} 0`) ||
		!strings.Contains(body, `test_outbox_events{state="published"} 1`) {
		t.Fatalf("published metric missing:\n%s", body)
	}
	if !strings.Contains(body, `test_outbox_publish_total{result="ok"} 1`) ||
		!strings.Contains(body, `test_outbox_publish_duration_seconds_count 1`) {
		t.Fatalf("publish metrics missing:\n%s", body)
	}
}
