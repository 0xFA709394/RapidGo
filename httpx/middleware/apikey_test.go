package middleware_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/rapidgo/rapidgo/auth"
	"github.com/rapidgo/rapidgo/httpx/middleware"
)

func TestAPIKeyAuthenticationAndAuthorization(t *testing.T) {
	authenticator, err := auth.NewStaticAPIKeys(map[string]auth.Principal{
		"service-secret": {UserID: "billing", Permissions: []string{"order:read"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	handler := middleware.APIKey(authenticator)(middleware.RequirePermissions("order:read")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		principal, _ := auth.PrincipalFrom(r.Context())
		_, _ = w.Write([]byte(principal.UserID))
	})))

	for _, key := range []string{"", "wrong"} {
		request := httptest.NewRequest(http.MethodGet, "/orders", nil)
		request.Header.Set("X-API-Key", key)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusUnauthorized {
			t.Fatalf("key %q response = %d", key, response.Code)
		}
	}
	request := httptest.NewRequest(http.MethodGet, "/orders", nil)
	request.Header.Set("X-API-Key", "service-secret")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK || response.Body.String() != "billing" {
		t.Fatalf("valid key response = %d %q", response.Code, response.Body.String())
	}

	forbidden := middleware.APIKey(authenticator)(middleware.RequirePermissions("order:write")(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})))
	request = httptest.NewRequest(http.MethodGet, "/orders", nil)
	request.Header.Set("X-API-Key", "service-secret")
	response = httptest.NewRecorder()
	forbidden.ServeHTTP(response, request)
	if response.Code != http.StatusForbidden {
		t.Fatalf("forbidden response = %d", response.Code)
	}
}

func TestAPIKeyAuthenticatorFailure(t *testing.T) {
	authenticator := func(context.Context, string) (auth.Principal, error) {
		return auth.Principal{}, errors.New("database unavailable")
	}
	handler := middleware.APIKey(authenticator)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	request := httptest.NewRequest(http.MethodGet, "/orders", nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("failure response = %d", response.Code)
	}
}

func TestAPIKeyRejectsEmptyPrincipal(t *testing.T) {
	authenticator := func(context.Context, string) (auth.Principal, error) {
		return auth.Principal{}, nil
	}
	handler := middleware.APIKey(authenticator)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Fatal("handler should not run for empty principal")
	}))
	request := httptest.NewRequest(http.MethodGet, "/orders", nil)
	request.Header.Set("X-API-Key", "service-secret")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("empty principal response = %d", response.Code)
	}
}
