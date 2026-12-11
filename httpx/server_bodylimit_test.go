package httpx_test

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/config"
	"github.com/rapidgo/rapidgo/httpx"
)

func TestServerMaxBodyBytes(t *testing.T) {
	s := httpx.NewServer(config.HTTP{
		Addr: "127.0.0.1:0", MaxBodyBytes: 8, ShutdownTimeout: time.Second,
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	s.Router().POST("/json", func(c *httpx.Ctx) error {
		var input map[string]any
		if err := c.Bind(&input); err != nil {
			return err
		}
		return c.OK(input)
	})
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Stop(context.Background()) })

	resp, err := http.Post("http://"+s.Addr()+"/json", "application/json", bytes.NewBufferString(`{"long":"body"}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("content-length status = %d", resp.StatusCode)
	}

	req, err := http.NewRequest(http.MethodPost, "http://"+s.Addr()+"/json", bytes.NewBufferString(`{"long":"body"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.ContentLength = -1 // chunked
	req.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("chunked status = %d", resp.StatusCode)
	}
}
