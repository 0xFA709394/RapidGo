package httpx_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/config"
	"github.com/rapidgo/rapidgo/health"
	"github.com/rapidgo/rapidgo/httpx"
)

type failingListener struct {
	closed chan struct{}
	once   sync.Once
}

func (l *failingListener) Accept() (net.Conn, error) {
	<-l.closed
	return nil, errors.New("accept failed")
}
func (l *failingListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}
func (l *failingListener) Addr() net.Addr { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)} }

func TestServerReportsAsyncServeError(t *testing.T) {
	reg := health.New()
	lis := &failingListener{closed: make(chan struct{})}
	s := httpx.NewServer(config.HTTP{Addr: "127.0.0.1:0", ShutdownTimeout: time.Second},
		slog.New(slog.NewTextHandler(io.Discard, nil))).WithListener(lis).WithHealthRegistry(reg)
	s.Router().HandleRaw(http.MethodGet, "/readyz", reg.ReadyHandler())
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	_ = lis.Close()
	select {
	case err := <-s.Errors():
		if err == nil || err.Error() != "accept failed" {
			t.Fatalf("serve error = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("serve error not reported")
	}
	select {
	case <-s.Done():
	case <-time.After(time.Second):
		t.Fatal("serve goroutine did not stop")
	}
	recorder := httptest.NewRecorder()
	reg.ReadyHandler().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("readiness after serve error = %d", recorder.Code)
	}
	_ = s.Stop(context.Background())
}

func TestServerDoneAfterShutdown(t *testing.T) {
	s := httpx.NewServer(config.HTTP{Addr: "127.0.0.1:0", ShutdownTimeout: time.Second},
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	s.Router().GET("/ok", func(c *httpx.Ctx) error { return c.OK(nil) })
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	done := s.Done()
	if done == nil {
		t.Fatal("Done() is nil after Start")
	}
	if err := s.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Done() not closed after Stop")
	}
}
