package client_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/rapidgo/rapidgo/httpx/client"
)

func TestClientCheckRedirect(t *testing.T) {
	var finalCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "/final", http.StatusFound)
			return
		}
		finalCalls.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	checked := false
	c, err := client.New(server.URL, client.Options{
		MaxAttempts: 1,
		CheckRedirect: func(_ *http.Request, via []*http.Request) error {
			checked = true
			if len(via) != 1 {
				t.Errorf("redirect history = %d", len(via))
			}
			return http.ErrUseLastResponse
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	err = c.Get(context.Background(), "/redirect", nil)
	var httpErr *client.HTTPError
	if !errors.As(err, &httpErr) || httpErr.StatusCode != http.StatusFound {
		t.Fatalf("redirect error = %#v", err)
	}
	if !checked || finalCalls.Load() != 0 {
		t.Fatalf("checked = %t, final calls = %d", checked, finalCalls.Load())
	}
}
