package middleware

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/errorsx"
	"github.com/rapidgo/rapidgo/httpx"
)

func TestDeprecationHeadersAndPassThrough(t *testing.T) {
	now := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	sunset := now.Add(24 * time.Hour)
	called := false
	router := httpx.NewRouter()
	group := router.Group("/api/v1", Deprecated(DeprecationOptions{
		Version: "v1",
		Sunset:  sunset,
		Link:    "https://docs.example.com/api/v1",
		Message: "v1 is deprecated",
		Now:     func() time.Time { return now },
	}))
	group.GET("/users", func(c *httpx.Ctx) error {
		called = true
		return c.OK(map[string]string{"ok": "yes"})
	})

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/users", nil))
	if rec.Code != http.StatusOK || !called {
		t.Fatalf("status=%d called=%v body=%s", rec.Code, called, rec.Body.String())
	}
	if got := rec.Header().Get("Deprecation"); got != "true" {
		t.Fatalf("deprecation = %q", got)
	}
	if got := rec.Header().Get("Sunset"); got != sunset.Format(http.TimeFormat) {
		t.Fatalf("sunset = %q", got)
	}
	if got := rec.Header().Get("Link"); got != `<https://docs.example.com/api/v1>; rel="deprecation"` {
		t.Fatalf("link = %q", got)
	}
	if got := rec.Header().Get("X-API-Version"); got != "v1" {
		t.Fatalf("version = %q", got)
	}
}

func TestDeprecatedAtHeader(t *testing.T) {
	at := time.Date(2023, 6, 1, 12, 0, 0, 0, time.UTC)
	router := httpx.NewRouter()
	router.GET("/old", func(c *httpx.Ctx) error { return c.OK(nil) }, Deprecated(DeprecationOptions{DeprecatedAt: at}))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/old", nil))
	want := "@" + strconv.FormatInt(at.Unix(), 10)
	if got := rec.Header().Get("Deprecation"); got != want {
		t.Fatalf("deprecation = %q, want %q", got, want)
	}
}

func TestDeprecationRejectAfterSunset(t *testing.T) {
	now := time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC)
	sunset := now.Add(-time.Hour)
	called := false
	router := httpx.NewRouter()
	router.GET("/old", func(c *httpx.Ctx) error {
		called = true
		return c.OK(nil)
	}, Deprecated(DeprecationOptions{
		Sunset:            sunset,
		Message:           "v1 sunset",
		RejectAfterSunset: true,
		Now:               func() time.Time { return now },
	}))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/old", nil))
	if rec.Code != http.StatusGone || called {
		t.Fatalf("status=%d called=%v", rec.Code, called)
	}
	var env struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil || env.Code != errorsx.CodeGone || env.Msg != "v1 sunset" {
		t.Fatalf("body = %s, %v", rec.Body.String(), err)
	}
	if got := rec.Header().Get("Sunset"); got == "" {
		t.Fatal("sunset header missing on rejection")
	}
}

func TestDeprecationLinkSanitizedAndNoSunset(t *testing.T) {
	router := httpx.NewRouter()
	router.GET("/old", func(c *httpx.Ctx) error { return c.OK(nil) }, Deprecated(DeprecationOptions{
		Link:              "https://docs.example.com/\r\nX-Evil: 1",
		RejectAfterSunset: true, // 没有 sunset 不应拒绝
	}))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/old", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if got := rec.Header().Get("Link"); got != "" {
		t.Fatalf("unsafe link header = %q", got)
	}
	if got := rec.Header().Get("X-Evil"); got != "" {
		t.Fatal("header injection occurred")
	}
}
