package orm_test

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rapidgo/rapidgo/config"
	"github.com/rapidgo/rapidgo/metrics"
	"github.com/rapidgo/rapidgo/orm"
)

func TestDatabasePoolMetrics(t *testing.T) {
	registry := metrics.New("test")
	db, err := orm.Open(config.DB{
		Enabled: true, Driver: "sqlite", DSN: filepath.Join(t.TempDir(), "db.sqlite"),
		MaxOpenConns: 4,
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	db.WithMetrics(registry)
	if err := db.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer db.Stop(context.Background())
	if err := db.Exec("SELECT 1").Error; err != nil {
		t.Fatal(err)
	}
	db.CollectMetrics()
	rec := httptest.NewRecorder()
	registry.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := rec.Body.String()
	for _, name := range []string{"test_db_open_connections", "test_db_in_use_connections", "test_db_idle_connections"} {
		if !strings.Contains(body, name) {
			t.Fatalf("%s missing:\n%s", name, body)
		}
	}
	if !strings.Contains(body, "test_db_open_connections 1") {
		t.Fatalf("open connections metric:\n%s", body)
	}
	if !strings.Contains(body, `test_db_queries_total{result="ok"}`) ||
		!strings.Contains(body, "test_db_query_duration_seconds_count") {
		t.Fatalf("query metrics missing:\n%s", body)
	}
}
