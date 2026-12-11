package cache_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"

	"github.com/rapidgo/rapidgo/cache"
	"github.com/rapidgo/rapidgo/config"
	"github.com/rapidgo/rapidgo/metrics"
)

func TestRedisPoolMetrics(t *testing.T) {
	mr := miniredis.RunT(t)
	registry := metrics.New("test")
	client, err := cache.Open(config.Redis{
		Enabled: true, Driver: "redisx", Addr: mr.Addr(), PoolSize: 4,
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	client.WithMetrics(registry)
	if err := client.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer client.Stop(context.Background())
	if err := client.Set(context.Background(), "k", "v", time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Get(context.Background(), "k"); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Get(context.Background(), "missing"); !errors.Is(err, cache.ErrNotFound) {
		t.Fatalf("missing get = %v", err)
	}
	rec := httptest.NewRecorder()
	registry.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := rec.Body.String()
	for _, name := range []string{"test_redis_pool_open_connections", "test_redis_pool_idle_connections", "test_redis_pool_in_use_connections"} {
		if !strings.Contains(body, name) {
			t.Fatalf("%s missing:\n%s", name, body)
		}
	}
	if !strings.Contains(body, "test_cache_hits_total 1") || !strings.Contains(body, "test_cache_misses_total 1") {
		t.Fatalf("cache hit/miss metrics missing:\n%s", body)
	}
	if !strings.Contains(body, `test_redis_commands_total{command="SET",result="ok"} 1`) {
		t.Fatalf("redis command metric missing:\n%s", body)
	}
	if !strings.Contains(body, `test_redis_command_duration_seconds_count{command="SET"} 1`) {
		t.Fatalf("redis duration metric missing:\n%s", body)
	}
}
