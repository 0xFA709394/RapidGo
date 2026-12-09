package middleware_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/auth"
	"github.com/rapidgo/rapidgo/httpx/middleware"
)

func TestJWTWithKeyring(t *testing.T) {
	keyring, err := auth.NewTokenKeyring(map[string]string{"current": "secret"})
	if err != nil {
		t.Fatal(err)
	}
	handler := middleware.JWTWithKeyring(keyring, auth.TokenOptions{}, nil)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	claims := auth.NewClaims("rapidgo", "user-42", nil, nil, time.Hour)
	valid, err := auth.SignTokenWithKeyID("current", "secret", claims)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodGet, "/protected", nil)
	request.Header.Set("Authorization", "Bearer "+valid)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusNoContent {
		t.Fatalf("valid keyring token response = %d", recorder.Code)
	}

	unknown, err := auth.SignTokenWithKeyID("unknown", "other", claims)
	if err != nil {
		t.Fatal(err)
	}
	request = httptest.NewRequest(http.MethodGet, "/protected", nil)
	request.Header.Set("Authorization", "Bearer "+unknown)
	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("unknown kid response = %d", recorder.Code)
	}
}
