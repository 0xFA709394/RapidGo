package middleware_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/rapidgo/rapidgo/metrics"
	"github.com/rapidgo/rapidgo/redisx"

	"github.com/rapidgo/rapidgo/auth"
	"github.com/rapidgo/rapidgo/httpx/middleware"
)

func TestRedisRateLimitWindowAndHeaders(t *testing.T) {
	mr := miniredis.RunT(t)
	client := redisx.NewClient(redisx.Options{Addr: mr.Addr()})
	handler := middleware.RedisRateLimit(client, middleware.RedisRateLimitOptions{
		Limit: 2, Window: time.Minute,
	})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) }))

	for i := 1; i <= 2; i++ {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, rateLimitRequest("203.0.113.10", ""))
		if response.Code != http.StatusNoContent || response.Header().Get("X-RateLimit-Limit") != "2" {
			t.Fatalf("request %d response = %d, headers = %#v", i, response.Code, response.Header())
		}
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, rateLimitRequest("203.0.113.10", ""))
	if response.Code != http.StatusTooManyRequests || response.Header().Get("Retry-After") == "" ||
		response.Header().Get("X-RateLimit-Remaining") != "0" {
		t.Fatalf("limited response = %d, headers = %#v", response.Code, response.Header())
	}
	mr.FastForward(2 * time.Minute)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, rateLimitRequest("203.0.113.10", ""))
	if response.Code != http.StatusNoContent {
		t.Fatalf("response after window = %d", response.Code)
	}
}

func TestRedisRateLimitSharesInstancesAndSeparatesUsers(t *testing.T) {
	mr := miniredis.RunT(t)
	client := redisx.NewClient(redisx.Options{Addr: mr.Addr()})
	opts := middleware.RedisRateLimitOptions{Limit: 1, Window: time.Minute, KeyFunc: middleware.RateLimitByUser}
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
	firstInstance := middleware.RedisRateLimit(client, opts)(next)
	secondInstance := middleware.RedisRateLimit(client, opts)(next)

	response := httptest.NewRecorder()
	firstInstance.ServeHTTP(response, rateLimitRequest("203.0.113.10", "user-1"))
	if response.Code != http.StatusNoContent {
		t.Fatal(response.Code)
	}
	response = httptest.NewRecorder()
	secondInstance.ServeHTTP(response, rateLimitRequest("203.0.113.10", "user-1"))
	if response.Code != http.StatusTooManyRequests {
		t.Fatalf("second instance response = %d", response.Code)
	}
	response = httptest.NewRecorder()
	secondInstance.ServeHTTP(response, rateLimitRequest("203.0.113.10", "user-2"))
	if response.Code != http.StatusNoContent {
		t.Fatalf("different user response = %d", response.Code)
	}
}

func TestRedisRateLimitFailurePolicy(t *testing.T) {
	mr := miniredis.RunT(t)
	client := redisx.NewClient(redisx.Options{Addr: mr.Addr()})
	mr.Close()
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
	closed := middleware.RedisRateLimit(client, middleware.RedisRateLimitOptions{})(next)
	response := httptest.NewRecorder()
	closed.ServeHTTP(response, rateLimitRequest("203.0.113.10", ""))
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("fail-closed response = %d", response.Code)
	}
	open := middleware.RedisRateLimit(client, middleware.RedisRateLimitOptions{FailOpen: true})(next)
	response = httptest.NewRecorder()
	open.ServeHTTP(response, rateLimitRequest("203.0.113.10", ""))
	if response.Code != http.StatusNoContent {
		t.Fatalf("fail-open response = %d", response.Code)
	}
}

func rateLimitRequest(ip, userID string) *http.Request {
	request := httptest.NewRequest(http.MethodPost, "/login", nil)
	request.RemoteAddr = ip + ":1234"
	if userID != "" {
		request = request.WithContext(auth.WithPrincipal(context.Background(), auth.Principal{UserID: userID}))
	}
	return request
}

func TestRedisRateLimitMetric(t *testing.T) {
	mr := miniredis.RunT(t)
	client := redisx.NewClient(redisx.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	registry := metrics.New("test")
	handler := middleware.RedisRateLimit(client, middleware.RedisRateLimitOptions{Limit: 1, Window: time.Minute, Metrics: registry})(
		http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	for i := 0; i < 2; i++ {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	}
	rec := httptest.NewRecorder()
	registry.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if !strings.Contains(rec.Body.String(), `test_rate_limit_rejections_total{reason="limit",scope="redis"} 1`) {
		t.Fatalf("rate limit metric missing:\n%s", rec.Body.String())
	}
}
