package middleware_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rapidgo/rapidgo/httpx"
	"github.com/rapidgo/rapidgo/httpx/middleware"
)

func TestRequestIDValidation(t *testing.T) {
	tests := []struct {
		name     string
		incoming string
		wantSame bool
	}{
		{name: "valid upstream", incoming: "client-req_42.1", wantSame: true},
		{name: "too long", incoming: strings.Repeat("x", 129)},
		{name: "whitespace", incoming: "request id with spaces"},
		{name: "unicode", incoming: "请求-42"},
		{name: "empty"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var contextID string
			handler := middleware.RequestID(nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				contextID = httpx.RequestIDFrom(r.Context())
				w.WriteHeader(http.StatusNoContent)
			}))
			req := httptest.NewRequest(http.MethodGet, "/resource", nil)
			if tt.incoming != "" {
				req.Header.Set("X-Request-ID", tt.incoming)
			}
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, req)
			got := recorder.Header().Get("X-Request-ID")
			if got == "" || got != contextID {
				t.Fatalf("response/context request ID = %q/%q", got, contextID)
			}
			if tt.wantSame && got != tt.incoming {
				t.Fatalf("valid request ID = %q, want %q", got, tt.incoming)
			}
			if !tt.wantSame && got == tt.incoming {
				t.Fatalf("invalid request ID was accepted: %q", got)
			}
		})
	}
}
