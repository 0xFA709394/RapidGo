package mq

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rapidgo/rapidgo/metrics"
)

func TestDeadLetterMetric(t *testing.T) {
	bus := NewMemoryBus(nil)
	registry := metrics.New("test")
	handler, err := NewRetryHandler(func(context.Context, Message) error {
		return MarkPermanent(errors.New("bad payload"))
	}, RetryOptions{
		MaxAttempts: 1, DeadLetterTopic: "orders-dlq", Publisher: bus, Metrics: registry,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := handler(context.Background(), Message{Topic: "orders", Value: []byte("x")}); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	registry.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if !strings.Contains(rec.Body.String(), `test_mq_dead_letters_total{topic="orders"} 1`) {
		t.Fatalf("dead letter metric missing:\n%s", rec.Body.String())
	}
}
