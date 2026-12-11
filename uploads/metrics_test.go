package uploads

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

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
