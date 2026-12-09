package client_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/rapidgo/rapidgo/httpx/client"
)

func TestClientRawResponseMetadata(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/limited" {
			w.Header().Set("Retry-After", "30")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.Header().Set("ETag", `"version-42"`)
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte("created"))
	}))
	defer server.Close()
	c, err := client.New(server.URL, client.Options{MaxAttempts: 1})
	if err != nil {
		t.Fatal(err)
	}
	response, err := c.DoRawResponse(context.Background(), client.Request{Path: "/resource"})
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusCreated || response.Header.Get("ETag") != `"version-42"` || string(response.Body) != "created" {
		t.Fatalf("RawResponse = %#v", response)
	}

	err = c.Get(context.Background(), "/limited", nil)
	var httpErr *client.HTTPError
	if !errors.As(err, &httpErr) || httpErr.Header.Get("Retry-After") != "30" {
		t.Fatalf("HTTPError headers = %#v, err = %v", httpErr, err)
	}
}
