package middleware_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/httpx/middleware"
)

func TestSecurityHeadersDefaults(t *testing.T) {
	handler := middleware.SecurityHeaders()(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/", nil))
	if response.Header().Get("X-Content-Type-Options") != "nosniff" || response.Header().Get("X-Frame-Options") != "DENY" ||
		response.Header().Get("Referrer-Policy") != "strict-origin-when-cross-origin" || response.Header().Get("X-XSS-Protection") != "0" {
		t.Fatalf("default headers = %#v", response.Header())
	}
	if response.Header().Get("Content-Security-Policy") != "" || response.Header().Get("Strict-Transport-Security") != "" {
		t.Fatalf("zero options should preserve default behavior: %#v", response.Header())
	}
}

func TestSecurityHeadersWithOptions(t *testing.T) {
	handler := middleware.SecurityHeadersWithOptions(middleware.SecurityOptions{
		ContentSecurityPolicy: "default-src 'self'; frame-ancestors 'none'",
		PermissionsPolicy:     "camera=(), microphone=()",
		FrameOptions:          "SAMEORIGIN",
		ReferrerPolicy:        "no-referrer",
		HSTS:                  true,
		HSTSMaxAge:            2 * time.Hour,
		IncludeSubDomains:     true,
		Preload:               true,
	})(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/", nil))
	if response.Header().Get("Content-Security-Policy") != "default-src 'self'; frame-ancestors 'none'" ||
		response.Header().Get("Permissions-Policy") != "camera=(), microphone=()" ||
		response.Header().Get("X-Frame-Options") != "SAMEORIGIN" ||
		response.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("custom headers = %#v", response.Header())
	}
	if response.Header().Get("Strict-Transport-Security") != "max-age=7200; includeSubDomains; preload" {
		t.Fatalf("HSTS = %q", response.Header().Get("Strict-Transport-Security"))
	}
}

func TestSecurityHeadersRejectsNewlineInjection(t *testing.T) {
	handler := middleware.SecurityHeadersWithOptions(middleware.SecurityOptions{
		ContentSecurityPolicy: "default-src 'self'\r\nX-Evil: injected",
	})(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/", nil))
	if response.Header().Get("Content-Security-Policy") != "" {
		t.Fatalf("unsafe CSP = %q", response.Header().Get("Content-Security-Policy"))
	}
}
