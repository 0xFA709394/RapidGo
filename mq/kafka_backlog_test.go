package mq

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rapidgo/rapidgo/metrics"
)

func TestKafkaLag(t *testing.T) {
	if got := kafkaLag(10, 3, 0); got != 7 {
		t.Fatalf("lag = %d", got)
	}
	if got := kafkaLag(10, -1, 2); got != 8 {
		t.Fatalf("uncommitted lag = %d", got)
	}
	if got := kafkaLag(10, 10, 0); got != 0 {
		t.Fatalf("caught-up lag = %d", got)
	}
	if got := kafkaLag(-1, 0, 0); got != 0 {
		t.Fatalf("unknown latest lag = %d", got)
	}
	if got := kafkaLag(3, 5, 0); got != 0 {
		t.Fatalf("negative lag = %d", got)
	}
}

func TestKafkaBacklogValidation(t *testing.T) {
	var bus *KafkaBus
	if _, err := bus.Backlog(t.Context(), "topic", "group"); err == nil {
		t.Fatal("nil bus should fail")
	}
	bus, err := NewKafkaBus([]string{"127.0.0.1:1"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bus.Backlog(t.Context(), "", "group"); err == nil {
		t.Fatal("empty topic should fail")
	}
}

func TestKafkaBacklogMetric(t *testing.T) {
	m := metrics.New("test")
	m.RecordMQKafkaBacklog("orders", "workers", 42)
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := rec.Body.String()
	if !strings.Contains(body, `test_mq_kafka_backlog{group="workers",topic="orders"} 42`) {
		t.Fatalf("backlog metric missing:\n%s", body)
	}
}

func TestKafkaBacklogExceeded(t *testing.T) {
	if kafkaBacklogExceeded(11, 10) != true || kafkaBacklogExceeded(10, 10) != false || kafkaBacklogExceeded(0, -1) != false {
		t.Fatal("unexpected backlog threshold result")
	}
}

func TestKafkaBacklogLimitConfig(t *testing.T) {
	bus, err := NewKafkaBus([]string{"127.0.0.1:1"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	m := metrics.New("test")
	if bus.WithMetrics(m) != bus || bus.metrics != m {
		t.Fatal("WithMetrics did not bind metrics")
	}
	bus.WithBacklogLimit("orders", "workers", 100)
	if bus.backlogLimit == nil || bus.backlogLimit.Topic != "orders" || bus.backlogLimit.Group != "workers" || bus.backlogLimit.Max != 100 {
		t.Fatalf("limit = %+v", bus.backlogLimit)
	}
	bus.WithBacklogLimit("orders", "workers", -1)
	if bus.backlogLimit != nil {
		t.Fatal("negative max should disable backlog limit")
	}
}
