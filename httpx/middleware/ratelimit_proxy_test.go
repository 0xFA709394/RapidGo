package middleware_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/httpx/middleware"
)

func TestRateLimitPerIPProxyTrust(t *testing.T) {
	newHandler := func(trustProxy bool) http.Handler {
		return middleware.RateLimitPerIPWithOptions(middleware.PerIPRateLimitOptions{
			Rate: 1, Burst: 1, IdleTTL: time.Minute, TrustProxy: trustProxy,
		})(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		}))
	}
	request := func(forwarded string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/resource", nil)
		r.RemoteAddr = "198.51.100.10:4321"
		r.Header.Set("X-Forwarded-For", forwarded)
		return r
	}

	t.Run("direct ignores spoofed headers", func(t *testing.T) {
		handler := newHandler(false)
		first := httptest.NewRecorder()
		handler.ServeHTTP(first, request("192.0.2.1"))
		if first.Code != http.StatusNoContent {
			t.Fatalf("first response = %d", first.Code)
		}
		second := httptest.NewRecorder()
		handler.ServeHTTP(second, request("192.0.2.2"))
		if second.Code != http.StatusTooManyRequests {
			t.Fatalf("spoofed second response = %d, want shared RemoteAddr limit", second.Code)
		}
	})
	t.Run("trusted proxy uses forwarded addresses", func(t *testing.T) {
		handler := newHandler(true)
		for _, forwarded := range []string{"192.0.2.1", "192.0.2.2"} {
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, request(forwarded))
			if recorder.Code != http.StatusNoContent {
				t.Fatalf("forwarded %s response = %d", forwarded, recorder.Code)
			}
		}
	})
}

func TestClientIPFromTrustBoundary(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = "198.51.100.10:4321"
	r.Header.Set("X-Forwarded-For", "192.0.2.1, 192.0.2.2")
	if got := middleware.ClientIPFrom(r, false); got != "198.51.100.10" {
		t.Fatalf("direct ClientIPFrom() = %q", got)
	}
	if got := middleware.ClientIPFrom(r, true); got != "192.0.2.1" {
		t.Fatalf("trusted ClientIPFrom() = %q", got)
	}
}
