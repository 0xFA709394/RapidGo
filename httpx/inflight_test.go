package httpx_test

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/config"
	"github.com/rapidgo/rapidgo/httpx"
)

func TestServerMaxInflight(t *testing.T) {
	s := httpx.NewServer(config.HTTP{
		Addr: "127.0.0.1:0", MaxInflight: 1, ShutdownTimeout: time.Second,
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	started := make(chan struct{})
	release := make(chan struct{})
	var startOnce, releaseOnce sync.Once
	s.Router().GET("/slow", func(c *httpx.Ctx) error {
		startOnce.Do(func() { close(started) })
		<-release
		return c.OK("done")
	})
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		releaseOnce.Do(func() { close(release) })
		_ = s.Stop(context.Background())
	})

	firstDone := make(chan error, 1)
	go func() {
		resp, err := http.Get("http://" + s.Addr() + "/slow")
		if err == nil {
			_ = resp.Body.Close()
		}
		firstDone <- err
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("first request did not start")
	}
	resp, err := http.Get("http://" + s.Addr() + "/slow")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("second request status = %d, want 503", resp.StatusCode)
	}
	if retry := resp.Header.Get("Retry-After"); retry != "1" {
		t.Fatalf("Retry-After = %q", retry)
	}
	releaseOnce.Do(func() { close(release) })
	select {
	case err := <-firstDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("first request did not finish")
	}
	// 释放后新的请求可以恢复。
	resp, err = http.Get("http://" + s.Addr() + "/slow")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("post-release status = %d", resp.StatusCode)
	}
}
