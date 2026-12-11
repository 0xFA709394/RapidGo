package middleware_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/httpx/middleware"
)

func TestCORSWithOptionsPreflight(t *testing.T) {
	handler := middleware.CORSWithOptions(middleware.CORSOptions{
		AllowOrigins:     []string{"https://app.example.com"},
		AllowMethods:     []string{http.MethodPost},
		AllowHeaders:     []string{"Content-Type", "X-CSRF-Token"},
		ExposeHeaders:    []string{"X-Request-ID"},
		AllowCredentials: true,
		MaxAge:           10 * time.Minute,
	})(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	request := httptest.NewRequest(http.MethodOptions, "/orders", nil)
	request.Header.Set("Origin", "https://app.example.com")
	request.Header.Set("Access-Control-Request-Method", "POST")
	request.Header.Set("Access-Control-Request-Headers", "Content-Type,X-CSRF-Token")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusNoContent || response.Header().Get("Access-Control-Allow-Origin") != "https://app.example.com" ||
		response.Header().Get("Access-Control-Allow-Credentials") != "true" || response.Header().Get("Access-Control-Max-Age") != "600" {
		t.Fatalf("preflight = %d, %#v", response.Code, response.Header())
	}
	if response.Header().Get("Access-Control-Allow-Headers") != "Content-Type,X-CSRF-Token" ||
		response.Header().Get("Access-Control-Expose-Headers") != "X-Request-ID" {
		t.Fatalf("preflight headers = %#v", response.Header())
	}
}

func TestCORSRejectsOriginAndRequestedHeaders(t *testing.T) {
	handler := middleware.CORSWithOptions(middleware.CORSOptions{
		AllowOrigins: []string{"https://app.example.com"},
		AllowHeaders: []string{"Content-Type"},
	})(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	for _, test := range []struct{ origin, headers string }{
		{"https://evil.example.com", "Content-Type"},
		{"https://app.example.com", "X-Admin-Token"},
	} {
		request := httptest.NewRequest(http.MethodOptions, "/orders", nil)
		request.Header.Set("Origin", test.origin)
		request.Header.Set("Access-Control-Request-Method", "POST")
		request.Header.Set("Access-Control-Request-Headers", test.headers)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusForbidden {
			t.Fatalf("origin %q headers %q response = %d", test.origin, test.headers, response.Code)
		}
	}
}

func TestCORSActualRequestCredentialsOptional(t *testing.T) {
	handler := middleware.CORSWithOptions(middleware.CORSOptions{})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	request := httptest.NewRequest(http.MethodGet, "/orders", nil)
	request.Header.Set("Origin", "https://app.example.com")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Header().Get("Access-Control-Allow-Origin") != "https://app.example.com" ||
		response.Header().Get("Access-Control-Allow-Credentials") != "" {
		t.Fatalf("actual response = %#v", response.Header())
	}
}

func TestCORSWildcardReflectsOriginWithCredentials(t *testing.T) {
	handler := middleware.CORSWithOptions(middleware.CORSOptions{
		AllowOrigins:     []string{"*"},
		AllowCredentials: true,
	})(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	request := httptest.NewRequest(http.MethodGet, "/orders", nil)
	request.Header.Set("Origin", "https://app.example.com")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Header().Get("Access-Control-Allow-Origin") != "https://app.example.com" ||
		response.Header().Get("Access-Control-Allow-Credentials") != "true" {
		t.Fatalf("wildcard response = %#v", response.Header())
	}
}
