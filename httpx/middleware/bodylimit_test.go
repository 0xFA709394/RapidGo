package middleware_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rapidgo/rapidgo/errorsx"
	"github.com/rapidgo/rapidgo/httpx"
	"github.com/rapidgo/rapidgo/httpx/middleware"
)

func TestBodyLimitContentLength(t *testing.T) {
	r := httpx.NewRouter()
	r.Use(middleware.BodyLimit(8))
	r.POST("/x", func(c *httpx.Ctx) error { return c.OK(nil) })
	ts := httptest.NewServer(r)
	defer ts.Close()
	resp, err := http.Post(ts.URL+"/x", "application/json", strings.NewReader(`{"long":"body"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413", resp.StatusCode)
	}
	var envelope struct {
		Code int `json:"code"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&envelope); err != nil || envelope.Code != errorsx.CodePayloadTooLarge {
		t.Fatalf("envelope = %+v %v", envelope, err)
	}
}

func TestBodyLimitChunkedBind(t *testing.T) {
	r := httpx.NewRouter()
	r.Use(middleware.BodyLimit(8))
	r.POST("/x", func(c *httpx.Ctx) error {
		var input map[string]any
		if err := c.Bind(&input); err != nil {
			return err
		}
		return c.OK(input)
	})
	ts := httptest.NewServer(r)
	defer ts.Close()
	req, err := http.NewRequest(http.MethodPost, ts.URL+"/x", io.NopCloser(bytes.NewBufferString(`{"long":"body"}`)))
	if err != nil {
		t.Fatal(err)
	}
	req.ContentLength = -1 // force chunked
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413", resp.StatusCode)
	}
}
