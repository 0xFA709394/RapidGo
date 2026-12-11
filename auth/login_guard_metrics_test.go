package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/alicebob/miniredis/v2"

	"github.com/rapidgo/rapidgo/metrics"
	"github.com/rapidgo/rapidgo/redisx"
)

func TestLoginGuardMetrics(t *testing.T) {
	mr := miniredis.RunT(t)
	client := redisx.NewClient(redisx.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	registry := metrics.New("test")
	guard, err := NewLoginGuard(client, LoginGuardOptions{MaxAttempts: 1, Metrics: registry})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := guard.Fail(ctx, "user-1"); err == nil {
		t.Fatal("expected lock after first failure")
	}
	if err := guard.Check(ctx, "user-1"); err == nil {
		t.Fatal("expected locked check")
	}
	if err := guard.Succeed(ctx, "user-1"); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	registry.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := rec.Body.String()
	for _, want := range []string{
		`test_auth_events_total{event="failed"} 1`,
		`test_auth_events_total{event="locked"} 2`,
		`test_auth_events_total{event="succeeded"} 1`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %s:\n%s", want, body)
		}
	}
}
