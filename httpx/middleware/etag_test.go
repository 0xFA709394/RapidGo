package middleware_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rapidgo/rapidgo/httpx"
	"github.com/rapidgo/rapidgo/httpx/middleware"
)

func TestETagAndNotModified(t *testing.T) {
	payload := `{"status":"ok"}`
	handler := middleware.ETag(1024)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(payload))
	}))
	first := httptest.NewRecorder()
	handler.ServeHTTP(first, httptest.NewRequest(http.MethodGet, "/status", nil))
	etag := first.Header().Get("ETag")
	if first.Code != http.StatusOK || etag == "" || first.Body.String() != payload {
		t.Fatalf("first response = %d, etag = %q, body = %q", first.Code, etag, first.Body.String())
	}
	request := httptest.NewRequest(http.MethodGet, "/status", nil)
	request.Header.Set("If-None-Match", "W/"+etag)
	second := httptest.NewRecorder()
	handler.ServeHTTP(second, request)
	if second.Code != http.StatusNotModified || second.Body.Len() != 0 || second.Header().Get("ETag") != etag {
		t.Fatalf("304 response = %d, etag = %q, body = %q", second.Code, second.Header().Get("ETag"), second.Body.String())
	}
	request = httptest.NewRequest(http.MethodGet, "/status", nil)
	request.Header.Set("If-None-Match", `"different"`)
	third := httptest.NewRecorder()
	handler.ServeHTTP(third, request)
	if third.Code != http.StatusOK || third.Body.String() != payload {
		t.Fatalf("nonmatching response = %d, body = %q", third.Code, third.Body.String())
	}
}

func TestETagSkipsPostAndLargeResponse(t *testing.T) {
	payload := strings.Repeat("x", 33)
	handler := middleware.ETag(16)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(payload))
	}))
	post := httptest.NewRecorder()
	handler.ServeHTTP(post, httptest.NewRequest(http.MethodPost, "/resource", nil))
	if post.Header().Get("ETag") != "" {
		t.Fatal("POST should not have ETag")
	}
	large := httptest.NewRecorder()
	handler.ServeHTTP(large, httptest.NewRequest(http.MethodGet, "/resource", nil))
	if large.Header().Get("ETag") != "" || large.Body.String() != payload {
		t.Fatalf("large response ETag = %q, len = %d", large.Header().Get("ETag"), large.Body.Len())
	}
}

func TestETagHonorsHandlerValue(t *testing.T) {
	handler := middleware.ETag(1024)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"version-1"`)
		_, _ = w.Write([]byte("payload"))
	}))
	request := httptest.NewRequest(http.MethodGet, "/resource", nil)
	request.Header.Set("If-None-Match", "*")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusNotModified || response.Header().Get("ETag") != `"version-1"` {
		t.Fatalf("handler ETag response = %d, %#v", response.Code, response.Header())
	}
}

func TestETagLeavesSSEStreaming(t *testing.T) {
	router := httpx.NewRouter()
	router.Use(middleware.ETag(1))
	router.GET("/events", func(c *httpx.Ctx) error {
		stream, err := c.SSE()
		if err != nil {
			return err
		}
		return stream.Send(httpx.SSEvent{Data: "ok"})
	})
	server := httptest.NewServer(router)
	defer server.Close()
	response, err := http.Get(server.URL + "/events")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)
	if response.Header.Get("ETag") != "" || !strings.Contains(string(body), "data: ok") {
		t.Fatalf("SSE ETag = %q, body = %q", response.Header.Get("ETag"), body)
	}
}
