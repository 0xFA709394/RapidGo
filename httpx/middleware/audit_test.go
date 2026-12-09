package middleware_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/rapidgo/rapidgo/auth"
	"github.com/rapidgo/rapidgo/httpx"
	"github.com/rapidgo/rapidgo/httpx/middleware"
)

type auditCollector struct {
	mu      sync.Mutex
	entries []middleware.AuditEntry
}

func (c *auditCollector) sink(_ context.Context, entry middleware.AuditEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries = append(c.entries, entry)
}

func TestAuditCapturesPrincipalAndResponse(t *testing.T) {
	collector := &auditCollector{}
	handler := middleware.Audit(collector.sink)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
	}))
	request := httptest.NewRequest(http.MethodPost, "/orders", nil)
	request.RemoteAddr = "203.0.113.10:1234"
	ctx := auth.WithPrincipal(request.Context(), auth.Principal{UserID: "admin-42", TenantID: "tenant-42", Roles: []string{"admin"}})
	ctx = httpx.WithRequestID(ctx, "req-42")
	handler.ServeHTTP(httptest.NewRecorder(), request.WithContext(ctx))

	if len(collector.entries) != 1 {
		t.Fatalf("audit entries = %d", len(collector.entries))
	}
	entry := collector.entries[0]
	if entry.UserID != "admin-42" || entry.TenantID != "tenant-42" || len(entry.Roles) != 1 || entry.Roles[0] != "admin" ||
		entry.Method != http.MethodPost || entry.Path != "/orders" || entry.Status != http.StatusCreated ||
		entry.ClientIP != "203.0.113.10" || entry.RequestID != "req-42" || entry.Time.IsZero() {
		t.Fatalf("audit entry = %#v", entry)
	}
}

func TestAuditDefaultsToMutationsAndCapturesFailures(t *testing.T) {
	collector := &auditCollector{}
	handler := middleware.Audit(collector.sink)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/orders", nil))
	if len(collector.entries) != 0 {
		t.Fatal("GET should be skipped by default")
	}
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodDelete, "/orders/42", nil))
	if len(collector.entries) != 1 || collector.entries[0].Status != http.StatusForbidden {
		t.Fatalf("failure entries = %#v", collector.entries)
	}

	handler = middleware.Audit(collector.sink, http.MethodGet)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/orders", nil))
	if len(collector.entries) != 2 {
		t.Fatalf("explicit GET entries = %#v", collector.entries)
	}
}

func TestAuditCapturesPanicAndRepanics(t *testing.T) {
	collector := &auditCollector{}
	handler := middleware.Audit(collector.sink)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("boom")
	}))
	defer func() {
		if recover() == nil {
			t.Fatal("expected panic")
		}
		if len(collector.entries) != 1 || collector.entries[0].Status != http.StatusInternalServerError {
			t.Fatalf("panic entries = %#v", collector.entries)
		}
	}()
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/orders", nil))
}
