package redisx

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"

	"github.com/rapidgo/rapidgo/metrics"
)

func TestSlowCommandCallback(t *testing.T) {
	mr := miniredis.RunT(t)
	calls := make(chan struct {
		command  string
		duration time.Duration
	}, 1)
	client := NewClient(Options{
		Addr: mr.Addr(), SlowQueryThreshold: time.Nanosecond,
		SlowLog: func(command string, duration time.Duration) {
			calls <- struct {
				command  string
				duration time.Duration
			}{command, duration}
		},
	})
	t.Cleanup(func() { _ = client.Close() })
	if err := client.Ping(context.Background()).Err(); err != nil {
		t.Fatal(err)
	}
	select {
	case call := <-calls:
		if call.command != "PING" || call.duration <= 0 {
			t.Fatalf("call = %+v", call)
		}
	case <-time.After(time.Second):
		t.Fatal("slow command callback not invoked")
	}
}

func TestSlowCommandRateLimit(t *testing.T) {
	mr := miniredis.RunT(t)
	var count int
	client := NewClient(Options{
		Addr: mr.Addr(), SlowQueryThreshold: time.Nanosecond, SlowLogMaxPerSecond: 1,
		SlowLog: func(string, time.Duration) { count++ },
	})
	t.Cleanup(func() { _ = client.Close() })
	for i := 0; i < 3; i++ {
		if err := client.Ping(context.Background()).Err(); err != nil {
			t.Fatal(err)
		}
	}
	if count != 1 {
		t.Fatalf("slow log count = %d, want 1", count)
	}
}

func TestSlowCommandDropMetric(t *testing.T) {
	mr := miniredis.RunT(t)
	registry := metrics.New("test")
	client := NewClient(Options{
		Addr: mr.Addr(), SlowQueryThreshold: time.Nanosecond, SlowLogMaxPerSecond: 1,
		SlowLog: func(string, time.Duration) {},
	}).WithMetrics(registry)
	t.Cleanup(func() { _ = client.Close() })
	for i := 0; i < 3; i++ {
		if err := client.Ping(context.Background()).Err(); err != nil {
			t.Fatal(err)
		}
	}
	rec := httptest.NewRecorder()
	registry.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if !strings.Contains(rec.Body.String(), "test_redis_slow_logs_dropped_total 2") {
		t.Fatalf("drop metric missing:\n%s", rec.Body.String())
	}
}
