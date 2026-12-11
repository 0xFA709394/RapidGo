package mq

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rapidgo/rapidgo/metrics"
)

func TestBusComponentBacklogCheck(t *testing.T) {
	bus := NewMemoryBus(nil)
	bus.mu.Lock()
	bus.subs["orders-dlq"] = []*memorySub{{topic: "orders-dlq", ch: make(chan Message, 2)}}
	bus.subs["orders-dlq"][0].ch <- Message{Topic: "orders-dlq"}
	bus.mu.Unlock()
	registry := metrics.New("test")
	component := NewBusComponent(bus).WithMetrics(registry).WithBacklogCheck("orders-dlq", "", 0)
	if err := component.HealthCheck(context.Background()); err == nil {
		t.Fatal("expected backlog limit error")
	}
	rec := httptest.NewRecorder()
	registry.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if !strings.Contains(rec.Body.String(), `test_mq_backlog{group="",topic="orders-dlq"} 1`) {
		t.Fatalf("backlog metric missing:\n%s", rec.Body.String())
	}
	component = NewBusComponent(bus).WithBacklogCheck("orders-dlq", "", 1)
	if err := component.HealthCheck(context.Background()); err != nil {
		t.Fatal(err)
	}
}
