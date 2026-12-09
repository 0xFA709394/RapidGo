package client_test

import (
	"context"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"testing"

	"github.com/rapidgo/rapidgo/httpx/client"
)

func TestClientCookieJar(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/login":
			http.SetCookie(w, &http.Cookie{Name: "session", Value: "session-42", Path: "/", HttpOnly: true})
			w.WriteHeader(http.StatusNoContent)
		case "/me":
			cookie, err := r.Cookie("session")
			if err != nil || cookie.Value != "session-42" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"user":"alice"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	c, err := client.New(server.URL, client.Options{MaxAttempts: 1, Jar: jar})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Get(context.Background(), "/login", nil); err != nil {
		t.Fatal(err)
	}
	var result map[string]string
	if err := c.Get(context.Background(), "/me", &result); err != nil {
		t.Fatal(err)
	}
	if result["user"] != "alice" {
		t.Fatalf("session response = %#v", result)
	}
}
