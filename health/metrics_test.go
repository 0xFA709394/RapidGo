package health_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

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

func TestHealthCheckCache(t *testing.T) {
	h := health.New().WithCache(20 * time.Millisecond)
	var calls atomic.Int32
	h.Register("db", health.CheckerFunc(func(context.Context) error {
		calls.Add(1)
		return nil
	}))
	h.Check(context.Background())
	h.Check(context.Background())
	if calls.Load() != 1 {
		t.Fatalf("cached calls = %d", calls.Load())
	}
	time.Sleep(30 * time.Millisecond)
	h.Check(context.Background())
	if calls.Load() != 2 {
		t.Fatalf("refreshed calls = %d", calls.Load())
	}
}

func TestHealthCheckConcurrencyLimit(t *testing.T) {
	h := health.New().WithConcurrency(2)
	var current, peak atomic.Int32
	for i := 0; i < 4; i++ {
		h.Register(fmt.Sprintf("dep-%d", i), health.CheckerFunc(func(context.Context) error {
			now := current.Add(1)
			for {
				old := peak.Load()
				if now <= old || peak.CompareAndSwap(old, now) {
					break
				}
			}
			time.Sleep(10 * time.Millisecond)
			current.Add(-1)
			return nil
		}))
	}
	h.Check(context.Background())
	if peak.Load() > 2 {
		t.Fatalf("peak concurrency = %d", peak.Load())
	}
}

func TestHealthCheckTimeout(t *testing.T) {
	h := health.New().WithTimeout(20 * time.Millisecond)
	h.Register("slow", health.CheckerFunc(func(ctx context.Context) error {
		time.Sleep(100 * time.Millisecond)
		return nil
	}))
	results := h.Check(context.Background())
	if results["slow"] == nil {
		t.Fatal("slow check should time out")
	}
}

func TestHealthCacheInvalidatedOnRegister(t *testing.T) {
	h := health.New().WithCache(time.Minute)
	var calls atomic.Int32
	h.Register("db", health.CheckerFunc(func(context.Context) error {
		calls.Add(1)
		return nil
	}))
	h.Check(context.Background())
	if calls.Load() != 1 {
		t.Fatalf("initial calls = %d", calls.Load())
	}
	h.Register("redis", health.CheckerFunc(func(context.Context) error {
		calls.Add(1)
		return nil
	}))
	h.Check(context.Background())
	if calls.Load() != 3 {
		t.Fatalf("after register calls = %d, want 3", calls.Load())
	}
}
