package health_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/rapidgo/rapidgo/health"
)

func TestReadyAllHealthy(t *testing.T) {
	reg := health.New()
	reg.Register("db", health.CheckerFunc(func(context.Context) error { return nil }))
	reg.Register("cache", health.CheckerFunc(func(context.Context) error { return nil }))

	rec := httptest.NewRecorder()
	reg.ReadyHandler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestReadyDependencyFailure(t *testing.T) {
	reg := health.New()
	reg.Register("db", health.CheckerFunc(func(context.Context) error { return nil }))
	reg.Register("cache", health.CheckerFunc(func(context.Context) error {
		return errors.New("connection refused")
	}))

	rec := httptest.NewRecorder()
	reg.ReadyHandler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503, got %d: %s", rec.Code, rec.Body.String())
	}
	if body := rec.Body.String(); body == "" || !contains(body, "cache") {
		t.Fatalf("failed dependency not listed: %s", body)
	}
}

func TestLiveHandler(t *testing.T) {
	reg := health.New()
	rec := httptest.NewRecorder()
	reg.LiveHandler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("liveness should always be 200, got %d", rec.Code)
	}
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (func() bool {
		for i := 0; i+len(sub) <= len(s); i++ {
			if s[i:i+len(sub)] == sub {
				return true
			}
		}
		return false
	})()
}
