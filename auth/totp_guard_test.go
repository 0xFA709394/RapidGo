package auth_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"

	"github.com/rapidgo/rapidgo/auth"
	"github.com/rapidgo/rapidgo/metrics"
	"github.com/rapidgo/rapidgo/redisx"
)

func TestTOTPGuardRejectsReplay(t *testing.T) {
	mr := miniredis.RunT(t)
	client := redisx.NewClient(redisx.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	registry := metrics.New("test")
	guard, err := auth.NewTOTPGuard(client, "")
	if err != nil {
		t.Fatal(err)
	}
	guard.WithMetrics(registry)
	secret, err := auth.NewTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	at := time.Unix(1_800_000_000, 0)
	code, err := auth.GenerateTOTP(secret, at, auth.TOTPOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := guard.Verify(context.Background(), "user-1", secret, code, at, auth.TOTPOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := guard.Verify(context.Background(), "user-1", secret, code, at, auth.TOTPOptions{}); !errors.Is(err, auth.ErrTOTPReplay) {
		t.Fatalf("replay error = %v", err)
	}
	rec := httptest.NewRecorder()
	registry.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := rec.Body.String()
	if !strings.Contains(body, `test_auth_events_total{event="totp_replay"} 1`) ||
		!strings.Contains(body, `test_auth_events_total{event="totp_verified"} 1`) {
		t.Fatalf("TOTP events missing:\n%s", body)
	}
}
