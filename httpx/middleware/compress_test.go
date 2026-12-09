package middleware_test

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rapidgo/rapidgo/httpx"
	"github.com/rapidgo/rapidgo/httpx/middleware"
)

func TestCompressLargeTextResponse(t *testing.T) {
	payload := strings.Repeat(`{"message":"rapidgo"}`, 100)
	handler := middleware.Compress(middleware.CompressionOptions{MinSize: 64})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(payload))
	}))
	request := httptest.NewRequest(http.MethodGet, "/large", nil)
	request.Header.Set("Accept-Encoding", "br, gzip")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Header().Get("Content-Encoding") != "gzip" || response.Header().Get("Vary") != "Accept-Encoding" {
		t.Fatalf("compression headers = %#v", response.Header())
	}
	reader, err := gzip.NewReader(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	decompressed, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	_ = reader.Close()
	if string(decompressed) != payload {
		t.Fatal("decompressed response differs from payload")
	}
}

func TestCompressSkipsSmallUnsupportedAndRejectedResponses(t *testing.T) {
	tests := []struct {
		name        string
		accept      string
		contentType string
	}{
		{name: "no gzip accepted", accept: "", contentType: "application/json"},
		{name: "gzip quality zero", accept: "gzip;q=0", contentType: "application/json"},
		{name: "binary content", accept: "gzip", contentType: "image/png"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			handler := middleware.Compress(middleware.CompressionOptions{MinSize: 1})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", tt.contentType)
				_, _ = w.Write([]byte("payload"))
			}))
			request := httptest.NewRequest(http.MethodGet, "/resource", nil)
			request.Header.Set("Accept-Encoding", tt.accept)
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Header().Get("Content-Encoding") == "gzip" || response.Body.String() != "payload" {
				t.Fatalf("response encoding = %q, body = %q", response.Header().Get("Content-Encoding"), response.Body.String())
			}
			if response.Header().Get("Vary") != "Accept-Encoding" {
				t.Fatalf("Vary = %q", response.Header().Get("Vary"))
			}
		})
	}
}

func TestCompressSkipsSmallResponse(t *testing.T) {
	handler := middleware.Compress(middleware.CompressionOptions{MinSize: 1024})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	request := httptest.NewRequest(http.MethodGet, "/small", nil)
	request.Header.Set("Accept-Encoding", "gzip")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Header().Get("Content-Encoding") != "" || response.Body.String() != `{"ok":true}` {
		t.Fatalf("small response = %#v, %q", response.Header(), response.Body.String())
	}
}

func TestCompressLeavesSSEUncompressed(t *testing.T) {
	router := httpx.NewRouter()
	router.Use(middleware.Compress(middleware.CompressionOptions{MinSize: 1}))
	router.GET("/events", func(c *httpx.Ctx) error {
		stream, err := c.SSE()
		if err != nil {
			return err
		}
		return stream.Send(httpx.SSEvent{Data: strings.Repeat("data", 100)})
	})
	server := httptest.NewServer(router)
	defer server.Close()
	request, _ := http.NewRequest(http.MethodGet, server.URL+"/events", nil)
	request.Header.Set("Accept-Encoding", "gzip")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)
	if response.Header.Get("Content-Encoding") == "gzip" || !strings.Contains(string(body), "data: datadatadata") {
		t.Fatalf("SSE headers = %#v, body = %q", response.Header, body)
	}
}
