package auth_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/alicebob/miniredis/v2"

	"github.com/rapidgo/rapidgo/auth"
	"github.com/rapidgo/rapidgo/metrics"
	"github.com/rapidgo/rapidgo/redisx"
)

func TestPasswordHistory(t *testing.T) {
	mr := miniredis.RunT(t)
	client := redisx.NewClient(redisx.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	registry := metrics.New("test")
	history, err := auth.NewPasswordHistory(client, auth.PasswordHistoryOptions{Limit: 2, Metrics: registry})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := history.Add(ctx, "user-1", "hash-old"); err != nil {
		t.Fatal(err)
	}
	if err := history.Check(ctx, "user-1", "hash-old"); !errors.Is(err, auth.ErrPasswordReused) {
		t.Fatalf("reuse check = %v", err)
	}
	if err := history.Check(ctx, "user-1", "hash-new"); err != nil {
		t.Fatal(err)
	}
	if err := history.Add(ctx, "user-1", "hash-new"); err != nil {
		t.Fatal(err)
	}
	if err := history.Add(ctx, "user-1", "hash-newer"); err != nil {
		t.Fatal(err)
	}
	// Limit=2 时 hash-old 被裁剪，不再命中。
	if err := history.Check(ctx, "user-1", "hash-old"); err != nil {
		t.Fatal(err)
	}
	if err := history.Check(ctx, "user-1", "hash-new"); !errors.Is(err, auth.ErrPasswordReused) {
		t.Fatalf("trimmed check = %v", err)
	}
	rec := httptest.NewRecorder()
	registry.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := rec.Body.String()
	if !strings.Contains(body, `test_auth_events_total{event="password_reused"} 2`) ||
		!strings.Contains(body, `test_auth_events_total{event="password_changed"} 3`) {
		t.Fatalf("password history metrics missing:\n%s", body)
	}
}
