package middleware_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/auth"
	"github.com/rapidgo/rapidgo/httpx/middleware"
	"github.com/rapidgo/rapidgo/idempotency"
)

func TestIdempotencyReplaysResponseAndRejectsDifferentPayload(t *testing.T) {
	var calls atomic.Int32
	handler := middleware.Idempotency(idempotency.NewMemoryStore(), middleware.IdempotencyOptions{})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":42}`))
	}))

	first := serveIdempotentRequest(handler, "/orders?source=test", "key-1", `{"amount":99}`, "")
	if first.Code != http.StatusCreated || first.Body.String() != `{"id":42}` {
		t.Fatalf("first response = %d %s", first.Code, first.Body.String())
	}
	second := serveIdempotentRequest(handler, "/orders?source=test", "key-1", `{"amount":99}`, "")
	if second.Code != http.StatusCreated || second.Body.String() != first.Body.String() {
		t.Fatalf("replayed response = %d %s", second.Code, second.Body.String())
	}
	if second.Header().Get("Idempotency-Replayed") != "true" || calls.Load() != 1 {
		t.Fatalf("replayed = %q, calls = %d", second.Header().Get("Idempotency-Replayed"), calls.Load())
	}

	conflict := serveIdempotentRequest(handler, "/orders?source=test", "key-1", `{"amount":100}`, "")
	if conflict.Code != http.StatusConflict || calls.Load() != 1 {
		t.Fatalf("different payload = %d, calls = %d", conflict.Code, calls.Load())
	}
	queryConflict := serveIdempotentRequest(handler, "/orders?source=other", "key-1", `{"amount":99}`, "")
	if queryConflict.Code != http.StatusConflict || calls.Load() != 1 {
		t.Fatalf("different query = %d, calls = %d", queryConflict.Code, calls.Load())
	}
}

func TestIdempotencyMergesConcurrentRequests(t *testing.T) {
	var calls atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	handler := middleware.Idempotency(idempotency.NewMemoryStore(), middleware.IdempotencyOptions{
		WaitInterval: time.Millisecond,
	})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			close(started)
		}
		<-release
		_, _ = w.Write([]byte("created"))
	}))

	const requestCount = 12
	responses := make([]*httptest.ResponseRecorder, requestCount)
	var wg sync.WaitGroup
	for i := range responses {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			responses[index] = serveIdempotentRequest(handler, "/orders", "concurrent-key", "payload", "")
		}(i)
	}
	<-started
	time.Sleep(20 * time.Millisecond)
	close(release)
	wg.Wait()

	if calls.Load() != 1 {
		t.Fatalf("handler calls = %d, want 1", calls.Load())
	}
	replays := 0
	for _, response := range responses {
		if response.Code != http.StatusOK || response.Body.String() != "created" {
			t.Fatalf("response = %d %q", response.Code, response.Body.String())
		}
		if response.Header().Get("Idempotency-Replayed") == "true" {
			replays++
		}
	}
	if replays != requestCount-1 {
		t.Fatalf("replayed responses = %d, want %d", replays, requestCount-1)
	}
}

func TestIdempotencySeparatesUsersAndRetriesServerErrors(t *testing.T) {
	var calls atomic.Int32
	store := idempotency.NewMemoryStore()
	handler := middleware.Idempotency(store, middleware.IdempotencyOptions{})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		call := calls.Add(1)
		if call == 3 {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("temporary"))
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))

	if response := serveIdempotentRequest(handler, "/orders", "shared-key", "payload", "user-1"); response.Code != 200 {
		t.Fatal(response.Code)
	}
	if response := serveIdempotentRequest(handler, "/orders", "shared-key", "payload", "user-2"); response.Code != 200 {
		t.Fatal(response.Code)
	}
	if response := serveIdempotentRequest(handler, "/orders", "retry-key", "payload", "user-1"); response.Code != 500 {
		t.Fatal("expected temporary failure")
	}
	if response := serveIdempotentRequest(handler, "/orders", "retry-key", "payload", "user-1"); response.Code != 200 {
		t.Fatalf("retry after 500 = %d", response.Code)
	}
	if calls.Load() != 4 {
		t.Fatalf("handler calls = %d, want 4", calls.Load())
	}
}

func TestIdempotencyRequiredAndOptionalKeys(t *testing.T) {
	var calls atomic.Int32
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = w.Write([]byte("ok"))
	})
	required := middleware.Idempotency(idempotency.NewMemoryStore(), middleware.IdempotencyOptions{Required: true})(next)
	response := serveIdempotentRequest(required, "/orders", "", "payload", "")
	if response.Code != http.StatusBadRequest || calls.Load() != 0 {
		t.Fatalf("missing required key = %d, calls = %d", response.Code, calls.Load())
	}

	optional := middleware.Idempotency(idempotency.NewMemoryStore(), middleware.IdempotencyOptions{})(next)
	serveIdempotentRequest(optional, "/orders", "", "payload", "")
	serveIdempotentRequest(optional, "/orders", "", "payload", "")
	if calls.Load() != 2 {
		t.Fatalf("requests without optional key calls = %d, want 2", calls.Load())
	}
}

func serveIdempotentRequest(handler http.Handler, target, key, body, userID string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, target, strings.NewReader(body))
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	if userID != "" {
		req = req.WithContext(auth.WithPrincipal(req.Context(), auth.Principal{UserID: userID}))
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, req)
	return response
}
