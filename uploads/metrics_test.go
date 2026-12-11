package uploads

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/metrics"
)

func TestUploadMetrics(t *testing.T) {
	registry := metrics.New("test")
	manager, _, _ := setup(t, Options{ChunkSize: 4, Metrics: registry})
	ctx := context.Background()
	view, err := manager.Create(ctx, CreateRequest{Size: 4})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.UploadChunk(ctx, view.ID, 0, strings.NewReader("data")); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Complete(ctx, view.ID); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	registry.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := rec.Body.String()
	if !strings.Contains(body, `test_upload_chunks_total{result="ok"} 1`) ||
		!strings.Contains(body, "test_upload_bytes_total 4") ||
		!strings.Contains(body, "test_upload_completed_total 1") ||
		!strings.Contains(body, `test_upload_sessions_total{result="created"} 1`) ||
		!strings.Contains(body, `test_upload_sessions_total{result="completed"} 1`) {
		t.Fatalf("upload metrics missing:\n%s", body)
	}
}

func TestUploadSessionCleanupMetric(t *testing.T) {
	registry := metrics.New("test")
	manager, _, _ := setup(t, Options{ChunkSize: 4, Metrics: registry})
	ctx := context.Background()
	if _, err := manager.Create(ctx, CreateRequest{Size: 4}); err != nil {
		t.Fatal(err)
	}
	manager.now = func() time.Time { return time.Now().Add(48 * time.Hour) }
	if cleaned, err := manager.Cleanup(ctx); err != nil || cleaned != 1 {
		t.Fatalf("cleanup = %d %v", cleaned, err)
	}
	rec := httptest.NewRecorder()
	registry.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if !strings.Contains(rec.Body.String(), `test_upload_sessions_total{result="cleaned"} 1`) {
		t.Fatalf("cleanup metric missing:\n%s", rec.Body.String())
	}
}

func TestJanitorMetrics(t *testing.T) {
	registry := metrics.New("test")
	manager, _, _ := setup(t, Options{ChunkSize: 4, Metrics: registry})
	ctx := context.Background()
	if _, err := manager.Create(ctx, CreateRequest{Size: 4}); err != nil {
		t.Fatal(err)
	}
	manager.now = func() time.Time { return time.Now().Add(48 * time.Hour) }
	janitor, err := NewJanitor(manager, 10*time.Millisecond, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if err := janitor.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer janitor.Stop(ctx)
	deadline := time.Now().Add(time.Second)
	for {
		rec := httptest.NewRecorder()
		registry.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
		if strings.Contains(rec.Body.String(), `test_upload_cleanup_runs_total{result="ok"} 1`) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("janitor metric not recorded")
		}
		time.Sleep(5 * time.Millisecond)
	}
}
