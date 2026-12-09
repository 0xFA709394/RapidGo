package middleware_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/rapidgo/rapidgo/bulkhead"
	"github.com/rapidgo/rapidgo/httpx/middleware"
)

func TestBulkheadMiddleware(t *testing.T) {
	limiter, _ := bulkhead.New(1, 0)
	handler := middleware.Bulkhead(limiter)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	release, _ := limiter.Acquire(context.Background())
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/work", nil))
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("full bulkhead response = %d", response.Code)
	}
	release()
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/work", nil))
	if response.Code != http.StatusNoContent {
		t.Fatalf("available bulkhead response = %d", response.Code)
	}
}
