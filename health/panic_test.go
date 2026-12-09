package health_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rapidgo/rapidgo/health"
)

func TestCheckRecoversCheckerPanic(t *testing.T) {
	reg := health.New()
	reg.Register("broken", health.CheckerFunc(func(context.Context) error {
		panic("boom")
	}))
	reg.Register("healthy", health.CheckerFunc(func(context.Context) error { return nil }))

	results := reg.Check(context.Background())
	if len(results) != 2 {
		t.Fatalf("expected two results, got %d", len(results))
	}
	if results["broken"] == nil || !strings.Contains(results["broken"].Error(), "boom") {
		t.Fatalf("expected panic as broken dependency error, got %v", results["broken"])
	}
	if results["healthy"] != nil {
		t.Fatalf("healthy dependency should pass, got %v", results["healthy"])
	}

	rec := httptest.NewRecorder()
	reg.ReadyHandler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503, got %d: %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Failed map[string]string `json:"failed"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !strings.Contains(body.Failed["broken"], "boom") {
		t.Fatalf("panic dependency not listed: %s", rec.Body.String())
	}
	if _, ok := body.Failed["healthy"]; ok {
		t.Fatalf("healthy dependency should not fail: %s", rec.Body.String())
	}
}
