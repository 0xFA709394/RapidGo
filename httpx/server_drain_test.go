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

func TestServerDrainDelayAllowsLoadBalancerRemoval(t *testing.T) {
	reg := health.New()
	s := httpx.NewServer(config.HTTP{
		Addr: "127.0.0.1:0", ShutdownTimeout: time.Second, DrainDelay: 100 * time.Millisecond,
	}, slog.New(slog.NewTextHandler(io.Discard, nil))).WithHealthRegistry(reg)
	s.Router().GET("/hello", func(c *httpx.Ctx) error { return c.OK("hello") })
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}

	stopDone := make(chan error, 1)
	go func() { stopDone <- s.Stop(context.Background()) }()
	deadline := time.Now().Add(time.Second)
	for {
		recorder := httptest.NewRecorder()
		reg.ReadyHandler().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/readyz", nil))
		if recorder.Code == http.StatusServiceUnavailable {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("server did not enter draining state")
		}
		time.Sleep(time.Millisecond)
	}

	resp, err := http.Get("http://" + s.Addr() + "/hello")
	if err != nil {
		t.Fatalf("business request during drain delay: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("business response during drain delay = %d", resp.StatusCode)
	}
	select {
	case err := <-stopDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Stop did not finish after drain delay")
	}
	if resp, err := http.Get("http://" + s.Addr() + "/hello"); err == nil {
		_ = resp.Body.Close()
		t.Fatal("listener should be closed after drain delay")
	}
}
