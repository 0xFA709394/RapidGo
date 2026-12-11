package client_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/bulkhead"
	"github.com/rapidgo/rapidgo/circuitbreaker"
	"github.com/rapidgo/rapidgo/httpx"
	"github.com/rapidgo/rapidgo/httpx/client"
)

func TestClientJSONRequestAndMetadata(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/base/users" || r.URL.Query().Get("notify") != "true" {
			t.Errorf("request = %s %s", r.Method, r.URL.String())
		}
		if r.Header.Get("X-Request-ID") != "req-42" || r.Header.Get("X-API-Key") != "secret" ||
			r.Header.Get("Content-Type") != "application/json" || r.Header.Get("Accept") != "application/json" {
			t.Errorf("headers = %#v", r.Header)
		}
		var input map[string]string
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil || input["name"] != "alice" {
			t.Errorf("body = %#v, %v", input, err)
		}
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"id": 42, "name": input["name"]})
	}))
	defer server.Close()

	c, err := client.New(server.URL+"/base", client.Options{
		MaxAttempts: 1,
		Headers:     http.Header{"X-Api-Key": []string{"secret"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := httpx.WithRequestID(context.Background(), "req-42")
	var result struct {
		ID   int    `json:"id"`
		Name string `json:"name"`
	}
	err = c.Do(ctx, client.Request{
		Method: http.MethodPost,
		Path:   "/users",
		Query:  url.Values{"notify": []string{"true"}},
		Body:   map[string]string{"name": "alice"},
	}, &result)
	if err != nil || result.ID != 42 || result.Name != "alice" {
		t.Fatalf("Do() = %#v, %v", result, err)
	}
}

func TestClientRetriesIdempotentRequest(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) < 3 {
			http.Error(w, "temporary", http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer server.Close()
	c := newRetryClient(t, server.URL)
	var result map[string]string
	if err := c.Get(context.Background(), "/health", &result); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 3 || result["status"] != "ok" {
		t.Fatalf("calls = %d, result = %#v", calls.Load(), result)
	}
}

func TestClientPostRetryRequiresIdempotencyKey(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.Error(w, "temporary", http.StatusInternalServerError)
	}))
	defer server.Close()
	c := newRetryClient(t, server.URL)
	err := c.Post(context.Background(), "/orders", map[string]int{"amount": 99}, nil)
	var httpErr *client.HTTPError
	if !errors.As(err, &httpErr) || httpErr.StatusCode != 500 || calls.Load() != 1 {
		t.Fatalf("POST error = %#v, calls = %d", err, calls.Load())
	}

	calls.Store(0)
	err = c.Do(context.Background(), client.Request{
		Method: http.MethodPost,
		Path:   "/orders",
		Header: http.Header{"Idempotency-Key": []string{"key-42"}},
		Body:   map[string]int{"amount": 99},
	}, nil)
	if !errors.As(err, &httpErr) || calls.Load() != 3 {
		t.Fatalf("idempotent POST error = %v, calls = %d", err, calls.Load())
	}
}

func TestClientReplaysPutBodyOnRetry(t *testing.T) {
	var calls atomic.Int32
	var bodies []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(body))
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_, _ = w.Write([]byte(`{"updated":true}`))
	}))
	defer server.Close()
	c := newRetryClient(t, server.URL)
	var result map[string]bool
	if err := c.Put(context.Background(), "/orders/42", map[string]string{"status": "paid"}, &result); err != nil {
		t.Fatal(err)
	}
	if len(bodies) != 2 || bodies[0] != bodies[1] || bodies[0] != `{"status":"paid"}` || !result["updated"] {
		t.Fatalf("bodies = %#v, result = %#v", bodies, result)
	}
}

func TestClientHTTPErrorAndResponseLimit(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/large" {
			_, _ = w.Write(make([]byte, 101))
			return
		}
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"code":40001,"msg":"invalid"}`))
	}))
	defer server.Close()
	c, err := client.New(server.URL, client.Options{MaxAttempts: 1, MaxResponseBytes: 100})
	if err != nil {
		t.Fatal(err)
	}
	err = c.Get(context.Background(), "/invalid", nil)
	var httpErr *client.HTTPError
	if !errors.As(err, &httpErr) || httpErr.StatusCode != 400 || string(httpErr.Body) != `{"code":40001,"msg":"invalid"}` {
		t.Fatalf("HTTP error = %#v", err)
	}
	if err := c.Get(context.Background(), "/large", nil); err == nil {
		t.Fatal("expected response size error")
	}
}

func TestClientCancellationStopsRetry(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		cancel()
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()
	c, err := client.New(server.URL, client.Options{
		MaxAttempts:    5,
		InitialBackoff: time.Hour,
		MaxBackoff:     time.Hour,
	})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	err = c.Get(ctx, "/cancel", nil)
	if !errors.Is(err, context.Canceled) || calls.Load() != 1 || time.Since(start) > time.Second {
		t.Fatalf("error = %v, calls = %d, elapsed = %s", err, calls.Load(), time.Since(start))
	}
}

func TestNewClientValidatesBaseURL(t *testing.T) {
	if _, err := client.New("://bad", client.Options{}); err == nil {
		t.Fatal("expected invalid URL error")
	}
	if _, err := client.New("ftp://example.com", client.Options{}); err == nil {
		t.Fatal("expected invalid scheme error")
	}
	if _, err := client.New("http://example.com", client.Options{MaxAttempts: -1}); err == nil {
		t.Fatal("expected negative option error")
	}
}

func TestClientCircuitBreaker(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer server.Close()
	breaker, err := circuitbreaker.New(circuitbreaker.Options{
		FailureThreshold: 1,
		SuccessThreshold: 1,
		OpenTimeout:      20 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	c, err := client.New(server.URL, client.Options{MaxAttempts: 1, Breaker: breaker})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Get(context.Background(), "/health", nil); err == nil {
		t.Fatal("expected downstream failure")
	}
	if breaker.State() != circuitbreaker.Open || calls.Load() != 1 {
		t.Fatalf("state = %s, calls = %d", breaker.State(), calls.Load())
	}
	if err := c.Get(context.Background(), "/health", nil); !errors.Is(err, circuitbreaker.ErrOpen) || calls.Load() != 1 {
		t.Fatalf("open breaker error = %v, calls = %d", err, calls.Load())
	}
	time.Sleep(30 * time.Millisecond)
	var result map[string]string
	if err := c.Get(context.Background(), "/health", &result); err != nil || result["status"] != "ok" {
		t.Fatalf("recovery error = %v, result = %#v", err, result)
	}
	if breaker.State() != circuitbreaker.Closed || calls.Load() != 2 {
		t.Fatalf("recovered state = %s, calls = %d", breaker.State(), calls.Load())
	}
}

func TestClientCircuitBreakerIgnoresClientErrors(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.Error(w, "bad request", http.StatusBadRequest)
	}))
	defer server.Close()
	breaker, _ := circuitbreaker.New(circuitbreaker.Options{FailureThreshold: 1})
	c, err := client.New(server.URL, client.Options{MaxAttempts: 1, Breaker: breaker})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := c.Get(context.Background(), "/invalid", nil); err == nil || errors.Is(err, circuitbreaker.ErrOpen) {
			t.Fatalf("request %d error = %v", i, err)
		}
	}
	if calls.Load() != 2 || breaker.State() != circuitbreaker.Closed {
		t.Fatalf("calls = %d, state = %s", calls.Load(), breaker.State())
	}
}

func TestClientBulkhead(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer server.Close()
	limiter, _ := bulkhead.New(1, 0)
	c, err := client.New(server.URL, client.Options{MaxAttempts: 1, Bulkhead: limiter})
	if err != nil {
		t.Fatal(err)
	}
	release, _ := limiter.Acquire(context.Background())
	if err := c.Get(context.Background(), "/work", nil); !errors.Is(err, bulkhead.ErrFull) || calls.Load() != 0 {
		t.Fatalf("full bulkhead error = %v, calls = %d", err, calls.Load())
	}
	release()
	var result map[string]string
	if err := c.Get(context.Background(), "/work", &result); err != nil || result["status"] != "ok" {
		t.Fatalf("available bulkhead error = %v, result = %#v", err, result)
	}
	if calls.Load() != 1 {
		t.Fatalf("server calls = %d", calls.Load())
	}
}

func newRetryClient(t *testing.T, baseURL string) *client.Client {
	t.Helper()
	c, err := client.New(baseURL, client.Options{
		MaxAttempts:    3,
		InitialBackoff: time.Millisecond,
		MaxBackoff:     2 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestClientMaxRequestBytes(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()
	c, err := client.New(srv.URL, client.Options{MaxRequestBytes: 4, MaxAttempts: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Post(context.Background(), "/", "too-long", nil); err == nil {
		t.Fatal("oversized request should fail")
	}
	if hits.Load() != 0 {
		t.Fatal("oversized request reached server")
	}
	var result map[string]bool
	if err := c.Post(context.Background(), "/", 1, &result); err != nil || !result["ok"] {
		t.Fatalf("small request = %+v %v", result, err)
	}
}
