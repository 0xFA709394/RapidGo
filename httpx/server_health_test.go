package httpx_test

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/config"
	"github.com/rapidgo/rapidgo/health"
	"github.com/rapidgo/rapidgo/httpx"
)

func TestServerLifecycleUpdatesReadiness(t *testing.T) {
	reg := health.New()
	reg.SetReady(false)
	s := httpx.NewServer(config.HTTP{Addr: "127.0.0.1:0", ShutdownTimeout: time.Second},
		slog.New(slog.NewTextHandler(io.Discard, nil))).WithHealthRegistry(reg)
	s.Router().HandleRaw(http.MethodGet, "/readyz", reg.ReadyHandler())
	s.Router().HandleRaw(http.MethodGet, "/healthz", reg.LiveHandler())
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}

	resp, err := http.Get("http://" + s.Addr() + "/readyz")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("readiness after Start = %d", resp.StatusCode)
	}
	if err := s.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}

	recorder := httptest.NewRecorder()
	reg.ReadyHandler().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("readiness after Stop = %d", recorder.Code)
	}
	recorder = httptest.NewRecorder()
	reg.LiveHandler().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("liveness after Stop = %d", recorder.Code)
	}
}
