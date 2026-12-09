package httpx_test

import (
	"bytes"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/httpx"
)

func TestDownloadSupportsRangeAndHEAD(t *testing.T) {
	modTime := time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC)
	ts := setup(t, func(r *httpx.Router) {
		r.GET("/report", func(c *httpx.Ctx) error {
			return c.Download(httpx.DownloadOptions{
				Filename: "报表.txt", ContentType: "text/plain; charset=utf-8", ModTime: modTime,
			}, bytes.NewReader([]byte("0123456789")))
		})
	})

	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/report", nil)
	req.Header.Set("Range", "bytes=2-5")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent || string(body) != "2345" {
		t.Fatalf("range response = %d, %q", resp.StatusCode, body)
	}
	if resp.Header.Get("Content-Range") != "bytes 2-5/10" || resp.Header.Get("Accept-Ranges") != "bytes" {
		t.Fatalf("range headers = %#v", resp.Header)
	}
	if !strings.Contains(resp.Header.Get("Content-Disposition"), "filename*=") ||
		resp.Header.Get("Cache-Control") != "no-store" || resp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("download headers = %#v", resp.Header)
	}

	resp, err = http.Head(ts.URL + "/report")
	if err != nil {
		t.Fatal(err)
	}
	body, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.ContentLength != 10 || len(body) != 0 {
		t.Fatalf("HEAD response = %d, length = %d, body = %q", resp.StatusCode, resp.ContentLength, body)
	}

	req, _ = http.NewRequest(http.MethodGet, ts.URL+"/report", nil)
	req.Header.Set("If-Modified-Since", modTime.Format(http.TimeFormat))
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotModified {
		t.Fatalf("conditional response = %d, want 304", resp.StatusCode)
	}
}

func TestDownloadRejectsInvalidOptions(t *testing.T) {
	ts := setup(t, func(r *httpx.Router) {
		r.GET("/bad-name", func(c *httpx.Ctx) error {
			return c.Download(httpx.DownloadOptions{Filename: "../secret.txt"}, bytes.NewReader(nil))
		})
		r.GET("/bad-type", func(c *httpx.Ctx) error {
			return c.Download(httpx.DownloadOptions{Filename: "a.txt", ContentType: "text/plain\r\nX-Bad: 1"}, bytes.NewReader(nil))
		})
		r.GET("/empty", func(c *httpx.Ctx) error {
			return c.Download(httpx.DownloadOptions{Filename: "a.txt"}, nil)
		})
	})
	for _, path := range []string{"/bad-name", "/bad-type", "/empty"} {
		code, _, _ := doJSON(t, http.MethodGet, ts.URL+path, "", nil)
		if code != http.StatusBadRequest {
			t.Fatalf("GET %s = %d, want 400", path, code)
		}
	}
}
