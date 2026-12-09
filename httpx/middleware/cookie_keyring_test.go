package middleware_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/auth"
	"github.com/rapidgo/rapidgo/httpx/middleware"
)

func TestJWTCookieWithKeyringRotation(t *testing.T) {
	keyring, err := auth.NewTokenKeyring(map[string]string{
		"old": "old-secret", "current": "current-secret",
	})
	if err != nil {
		t.Fatal(err)
	}
	handler := middleware.JWTCookieWithKeyring(keyring, "", auth.TokenOptions{}, nil)(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(middleware.UserIDFrom(r.Context())))
		}),
	)

	oldClaims := auth.NewClaims("rapidgo", "cookie-user", nil, nil, time.Hour)
	oldToken, err := auth.SignTokenWithKeyID("old", "old-secret", oldClaims)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodGet, "/me", nil)
	request.AddCookie(&http.Cookie{Name: middleware.DefaultTokenCookieName, Value: oldToken})
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK || recorder.Body.String() != "cookie-user" {
		t.Fatalf("old cookie response = %d, %q", recorder.Code, recorder.Body.String())
	}

	newClaims := auth.NewClaims("rapidgo", "bearer-user", nil, nil, time.Hour)
	newToken, err := auth.SignTokenWithKeyID("current", "current-secret", newClaims)
	if err != nil {
		t.Fatal(err)
	}
	request = httptest.NewRequest(http.MethodGet, "/me", nil)
	request.AddCookie(&http.Cookie{Name: middleware.DefaultTokenCookieName, Value: "invalid"})
	request.Header.Set("Authorization", "Bearer "+newToken)
	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK || recorder.Body.String() != "bearer-user" {
		t.Fatalf("current Bearer response = %d, %q", recorder.Code, recorder.Body.String())
	}

	unknown, err := auth.SignTokenWithKeyID("unknown", "other-secret", oldClaims)
	if err != nil {
		t.Fatal(err)
	}
	request = httptest.NewRequest(http.MethodGet, "/me", nil)
	request.AddCookie(&http.Cookie{Name: middleware.DefaultTokenCookieName, Value: unknown})
	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("unknown kid response = %d", recorder.Code)
	}
}
