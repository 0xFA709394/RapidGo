package worker

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/metrics"
)

func TestWorkerMetrics(t *testing.T) {
	pool, err := New(Options{Workers: 1, QueueSize: 2})
	if err != nil {
		t.Fatal(err)
	}
	registry := metrics.New("test")
	pool.WithMetrics(registry)
	if err := pool.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	if err := pool.Submit(context.Background(), "job", func(context.Context) error {
		close(done)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("task did not run")
	}
	deadline := time.Now().Add(time.Second)
	for pool.Stats().Active != 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	pool.CollectMetrics()
	rec := httptest.NewRecorder()
	registry.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := rec.Body.String()
	if !strings.Contains(body, "test_worker_active_tasks 0") ||
		!strings.Contains(body, "test_worker_succeeded_total 1") {
		t.Fatalf("worker metrics missing:\n%s", body)
	}
	if err := pool.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
}
