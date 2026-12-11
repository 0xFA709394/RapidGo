package cronx_test

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rapidgo/rapidgo/config"
	"github.com/rapidgo/rapidgo/cronx"
	"github.com/rapidgo/rapidgo/metrics"
)

func TestCronMetrics(t *testing.T) {
	registry := metrics.New("test")
	server := cronx.NewServer(config.Cron{}, slog.New(slog.NewTextHandler(io.Discard, nil))).WithMetrics(registry)
	if err := server.Add("cleanup", "@hourly", func(context.Context) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if err := server.Run(context.Background(), "cleanup"); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	registry.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := rec.Body.String()
	if !strings.Contains(body, `test_cron_runs_total{job="cleanup",result="ok"} 1`) ||
		!strings.Contains(body, `test_cron_duration_seconds_count{job="cleanup"} 1`) {
		t.Fatalf("cron metrics missing:\n%s", body)
	}
}

func TestCronNextRunMetric(t *testing.T) {
	registry := metrics.New("test")
	server := cronx.NewServer(config.Cron{}, slog.New(slog.NewTextHandler(io.Discard, nil))).WithMetrics(registry)
	if err := server.Add("cleanup", "@hourly", func(context.Context) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if err := server.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer server.Stop(context.Background())
	rec := httptest.NewRecorder()
	registry.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if !strings.Contains(rec.Body.String(), `test_cron_next_run_timestamp_seconds{job="cleanup"}`) {
		t.Fatalf("next run metric missing:\n%s", rec.Body.String())
	}
}
