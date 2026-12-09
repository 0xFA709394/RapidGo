package middleware_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/httpx/middleware"
)

func TestCSRFTokenSignAndVerify(t *testing.T) {
	token, err := middleware.SignCSRFToken("secret", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := middleware.VerifyCSRFToken("secret", token, time.Hour); err != nil {
		t.Fatal(err)
	}
	if err := middleware.VerifyCSRFToken("wrong", token, time.Hour); !errors.Is(err, middleware.ErrCSRFInvalid) {
		t.Fatalf("wrong secret error = %v", err)
	}
	old, _ := middleware.SignCSRFToken("secret", time.Now().Add(-2*time.Hour))
	if err := middleware.VerifyCSRFToken("secret", old, time.Hour); !errors.Is(err, middleware.ErrCSRFExpired) {
		t.Fatalf("expired token error = %v", err)
	}
	if err := middleware.VerifyCSRFToken("secret", token+"tampered", time.Hour); !errors.Is(err, middleware.ErrCSRFInvalid) {
		t.Fatalf("tampered token error = %v", err)
	}
}

func TestCSRFMiddleware(t *testing.T) {
	token, _ := middleware.SignCSRFToken("secret", time.Now())
	handler := middleware.CSRF("secret", middleware.CSRFOptions{})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	request := httptest.NewRequest(http.MethodPost, "/orders", nil)
	request.AddCookie(&http.Cookie{Name: "rapidgo_csrf", Value: token})
	request.Header.Set("X-CSRF-Token", token)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusNoContent {
		t.Fatalf("valid CSRF response = %d", response.Code)
	}

	request = httptest.NewRequest(http.MethodPost, "/orders", nil)
	request.AddCookie(&http.Cookie{Name: "rapidgo_csrf", Value: token})
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusForbidden {
		t.Fatalf("missing header response = %d", response.Code)
	}

	request = httptest.NewRequest(http.MethodGet, "/orders", nil)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusNoContent {
		t.Fatalf("safe method response = %d", response.Code)
	}
}

func TestSetCSRFCookie(t *testing.T) {
	recorder := httptest.NewRecorder()
	token, err := middleware.SetCSRFCookie(recorder, "secret", "", time.Hour, true)
	if err != nil {
		t.Fatal(err)
	}
	cookie := recorder.Result().Cookies()[0]
	if cookie.Name != "rapidgo_csrf" || cookie.Value != token || cookie.HttpOnly || !cookie.Secure ||
		cookie.SameSite != http.SameSiteStrictMode || cookie.Path != "/" {
		t.Fatalf("CSRF cookie = %#v", cookie)
	}
	if err := middleware.VerifyCSRFToken("secret", cookie.Value, time.Hour); err != nil {
		t.Fatal(err)
	}
}
