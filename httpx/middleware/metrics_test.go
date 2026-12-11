package middleware_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rapidgo/rapidgo/httpx/middleware"
	"github.com/rapidgo/rapidgo/metrics"
)

func TestHTTPInflightGauge(t *testing.T) {
	m := metrics.New("test")
	entered := make(chan struct{})
	release := make(chan struct{})
	handler := middleware.Metrics(m)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(entered)
		<-release
		w.WriteHeader(http.StatusNoContent)
	}))
	done := make(chan struct{})
	go func() {
		defer close(done)
		handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	}()
	<-entered
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if !strings.Contains(rec.Body.String(), "test_http_inflight_requests 1") {
		t.Fatalf("inflight should be 1:\n%s", rec.Body.String())
	}
	close(release)
	<-done
	rec = httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if !strings.Contains(rec.Body.String(), "test_http_inflight_requests 0") {
		t.Fatalf("inflight should be 0:\n%s", rec.Body.String())
	}
}

func TestHTTPBodySizeMetrics(t *testing.T) {
	m := metrics.New("test")
	handler := middleware.Metrics(m)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("hello"))
	}))
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", strings.NewReader("abc")))
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := rec.Body.String()
	if !strings.Contains(body, `test_http_request_bytes_sum{route="unmatched"} 3`) ||
		!strings.Contains(body, `test_http_response_bytes_sum{route="unmatched"} 5`) {
		t.Fatalf("body size metrics missing:\n%s", body)
	}
}
