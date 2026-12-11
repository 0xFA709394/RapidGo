package httpx

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestRouterRoutes(t *testing.T) {
	r := NewRouter()
	r.GET("/healthz", func(*Ctx) error { return nil })
	api := r.Group("/api/v1")
	api.POST("/users", func(*Ctx) error { return nil })
	api.GET("/users/{id}", func(*Ctx) error { return nil })
	r.HandleRaw(http.MethodGet, "/raw", http.NotFoundHandler())
	r.HandleFileServer("/static/", t.TempDir())

	routes := r.Routes()
	want := []RouteInfo{
		{http.MethodGet, "/healthz"},
		{http.MethodPost, "/api/v1/users"},
		{http.MethodGet, "/api/v1/users/{id}"},
		{http.MethodGet, "/raw"},
		{http.MethodGet, "/static/"},
	}
	if len(routes) != len(want) {
		t.Fatalf("routes = %#v, want %#v", routes, want)
	}
	for i := range want {
		if routes[i] != want[i] {
			t.Fatalf("route[%d] = %#v, want %#v", i, routes[i], want[i])
		}
	}

	// 返回值是快照，调用方修改不影响路由器。
	routes[0].Pattern = "/changed"
	if got := r.Routes()[0].Pattern; got != "/healthz" {
		t.Fatalf("mutating snapshot changed router: %s", got)
	}

	// 空路由器返回空切片而非 nil，便于直接序列化。
	empty := NewRouter().Routes()
	if empty == nil || len(empty) != 0 {
		t.Fatalf("empty routes = %#v", empty)
	}
}

func TestFileServerDisablesDirectoryListing(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "file.txt"), []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := NewRouter()
	r.HandleFileServer("/static/", dir)

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/static/", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("directory listing status = %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/static/file.txt", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != "ok" {
		t.Fatalf("file status = %d body=%q", rec.Code, rec.Body.String())
	}
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/static/.env", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("dotfile status = %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodHead, "/static/file.txt", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("HEAD status = %d", rec.Code)
	}
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outside, []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "escape.txt")); err == nil {
		rec = httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/static/escape.txt", nil))
		if rec.Code == http.StatusOK {
			t.Fatalf("symlink escaped static root: %d", rec.Code)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("index"), 0o600); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/static/", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != "index" {
		t.Fatalf("index status = %d body=%q", rec.Code, rec.Body.String())
	}
}

func TestFileServerCacheControl(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "app.js"), []byte("js"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := NewRouter()
	r.HandleFileServerWithCache("/static/", dir, "public, max-age=3600")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/static/app.js", nil))
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "public, max-age=3600" {
		t.Fatalf("cache control = %q status=%d", rec.Header().Get("Cache-Control"), rec.Code)
	}
}
