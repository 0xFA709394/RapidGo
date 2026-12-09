package health_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/rapidgo/rapidgo/health"
)

func TestRegistryReadinessDrain(t *testing.T) {
	reg := health.New()
	ready := reg.ReadyHandler()
	live := reg.LiveHandler()

	recorder := httptest.NewRecorder()
	ready.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("initial readiness = %d", recorder.Code)
	}

	reg.SetReady(false)
	recorder = httptest.NewRecorder()
	ready.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("draining readiness = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	recorder = httptest.NewRecorder()
	live.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("draining liveness = %d", recorder.Code)
	}

	reg.SetReady(true)
	recorder = httptest.NewRecorder()
	ready.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("restored readiness = %d", recorder.Code)
	}
}
