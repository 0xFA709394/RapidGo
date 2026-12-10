package httpx_test

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/rapidgo/rapidgo/httpx"
)

type interruptedReader struct{ wrote bool }

func (r *interruptedReader) Read(p []byte) (int, error) {
	if !r.wrote {
		r.wrote = true
		return copy(p, "partial"), nil
	}
	return 0, errors.New("source interrupted")
}

func TestCtxStreamDoesNotAppendEnvelope(t *testing.T) {
	ts := setup(t, func(r *httpx.Router) {
		r.GET("/object", func(c *httpx.Ctx) error {
			return c.Stream(httpx.StreamOptions{
				Filename: "report.txt", ContentType: "text/plain; charset=utf-8", ContentLength: 5,
			}, strings.NewReader("hello"))
		})
		r.GET("/interrupted", func(c *httpx.Ctx) error {
			return c.Stream(httpx.StreamOptions{}, &interruptedReader{})
		})
		r.GET("/wrote-then-error", func(c *httpx.Ctx) error {
			if err := c.OK("first"); err != nil {
				return err
			}
			return errors.New("after response")
		})
		r.GET("/invalid-options", func(c *httpx.Ctx) error {
			return c.Stream(httpx.StreamOptions{
				Filename: "../report.txt", ContentLength: 100,
			}, strings.NewReader("hello"))
		})
	})
	resp, err := http.Get(ts.URL + "/object")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if string(body) != "hello" || resp.Header.Get("Content-Length") != "5" ||
		!strings.Contains(resp.Header.Get("Content-Disposition"), "attachment") {
		t.Fatalf("stream response = %q, %#v", body, resp.Header)
	}

	resp, err = http.Get(ts.URL + "/interrupted")
	if err != nil {
		t.Fatal(err)
	}
	body, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if string(body) != "partial" || strings.Contains(string(body), "code") {
		t.Fatalf("interrupted response should not contain JSON error: %q", body)
	}

	resp, err = http.Get(ts.URL + "/wrote-then-error")
	if err != nil {
		t.Fatal(err)
	}
	body, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if strings.Contains(string(body), "internal error") || strings.Count(string(body), "{\"code\"") != 1 {
		t.Fatalf("response should contain only original envelope: %q", body)
	}

	code, _, header := doJSON(t, http.MethodGet, ts.URL+"/invalid-options", "", nil)
	if code != http.StatusBadRequest || header.Get("Content-Length") == "100" {
		t.Fatalf("invalid options response = %d, Content-Length = %q", code, header.Get("Content-Length"))
	}
}
