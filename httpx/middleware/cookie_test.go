package middleware_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/httpx/middleware"
)

func TestJWTCookieAuthenticationAndBearerFallback(t *testing.T) {
	token, err := middleware.SignToken("secret", "test", "user-42", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	handler := middleware.JWTCookie("secret", "")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(middleware.UserIDFrom(r.Context())))
	}))
	request := httptest.NewRequest(http.MethodGet, "/me", nil)
	request.AddCookie(&http.Cookie{Name: middleware.DefaultTokenCookieName, Value: token})
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK || response.Body.String() != "user-42" {
		t.Fatalf("cookie response = %d %q", response.Code, response.Body.String())
	}

	request = httptest.NewRequest(http.MethodGet, "/me", nil)
	request.AddCookie(&http.Cookie{Name: middleware.DefaultTokenCookieName, Value: "invalid"})
	request.Header.Set("Authorization", "Bearer "+token)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK || response.Body.String() != "user-42" {
		t.Fatalf("Bearer priority response = %d %q", response.Code, response.Body.String())
	}

	response = httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/me", nil))
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("missing token response = %d", response.Code)
	}
}

func TestSetAndClearTokenCookie(t *testing.T) {
	recorder := httptest.NewRecorder()
	middleware.SetTokenCookie(recorder, "", "token-value", time.Hour, true)
	cookies := recorder.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("cookies = %#v", cookies)
	}
	cookie := cookies[0]
	if cookie.Name != middleware.DefaultTokenCookieName || cookie.Value != "token-value" || !cookie.HttpOnly ||
		!cookie.Secure || cookie.SameSite != http.SameSiteStrictMode || cookie.Path != "/" || cookie.MaxAge != 3600 || cookie.Expires.IsZero() {
		t.Fatalf("token cookie = %#v", cookie)
	}

	recorder = httptest.NewRecorder()
	middleware.ClearTokenCookie(recorder, "", true)
	cookie = recorder.Result().Cookies()[0]
	if cookie.Value != "" || cookie.MaxAge != -1 || !cookie.HttpOnly || !cookie.Secure || cookie.SameSite != http.SameSiteStrictMode {
		t.Fatalf("cleared cookie = %#v", cookie)
	}
}
