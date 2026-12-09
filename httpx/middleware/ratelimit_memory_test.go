package middleware_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/httpx/middleware"
)

func TestRateLimitPerIPExpiresIdleEntryLazily(t *testing.T) {
	handler := middleware.RateLimitPerIP(1, 1, 20*time.Millisecond)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	request := func() *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/resource", nil)
		r.RemoteAddr = "192.0.2.10:1234"
		return r
	}
	first := httptest.NewRecorder()
	handler.ServeHTTP(first, request())
	if first.Code != http.StatusNoContent {
		t.Fatalf("first response = %d", first.Code)
	}
	limited := httptest.NewRecorder()
	handler.ServeHTTP(limited, request())
	if limited.Code != http.StatusTooManyRequests {
		t.Fatalf("second response = %d, want 429", limited.Code)
	}

	time.Sleep(30 * time.Millisecond)
	afterIdle := httptest.NewRecorder()
	handler.ServeHTTP(afterIdle, request())
	if afterIdle.Code != http.StatusNoContent {
		t.Fatalf("response after idle TTL = %d, want fresh limiter", afterIdle.Code)
	}
}
