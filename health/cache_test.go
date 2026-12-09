package health_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/rapidgo/rapidgo/health"
)

func TestHandlersDisableCaching(t *testing.T) {
	registry := health.New()
	registry.Register("failed", health.CheckerFunc(func(context.Context) error {
		return errors.New("unavailable")
	}))
	for name, handler := range map[string]http.Handler{
		"live": registry.LiveHandler(), "ready": registry.ReadyHandler(),
	} {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/health", nil))
		if recorder.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s Cache-Control = %q", name, recorder.Header().Get("Cache-Control"))
		}
	}
}
