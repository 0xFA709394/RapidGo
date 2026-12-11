package client_test

import (
	"context"
	"encoding/json"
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

func TestDefaultRedirectPolicySameOrigin(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/redirect", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/ok", http.StatusFound)
	})
	mux.HandleFunc("/ok", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]bool{"ok": true})
	})
	ts := httptest.NewServer(mux)
	defer ts.Close()
	c, err := client.New(ts.URL, client.Options{})
	if err != nil {
		t.Fatal(err)
	}
	var result map[string]bool
	if err := c.Get(context.Background(), "/redirect", &result); err != nil || !result["ok"] {
		t.Fatalf("same-origin redirect = %+v %v", result, err)
	}
}

func TestDefaultRedirectPolicyBlocksCrossOrigin(t *testing.T) {
	var targetHits int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		atomic.AddInt32(&targetHits, 1)
		_ = json.NewEncoder(w).Encode(map[string]bool{"ok": true})
	}))
	defer target.Close()
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	defer source.Close()
	c, err := client.New(source.URL, client.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Get(context.Background(), "/", nil); err == nil {
		t.Fatal("cross-origin redirect should fail")
	}
	if atomic.LoadInt32(&targetHits) != 0 {
		t.Fatal("cross-origin redirect target was reached")
	}
}

func TestMaxRedirectsDisable(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/again", http.StatusFound)
	}))
	defer ts.Close()
	c, err := client.New(ts.URL, client.Options{MaxRedirects: -1})
	if err != nil {
		t.Fatal(err)
	}
	var httpErr *client.HTTPError
	if err := c.Get(context.Background(), "/", nil); !errors.As(err, &httpErr) || httpErr.StatusCode != http.StatusFound {
		t.Fatalf("disabled redirect error = %v", err)
	}
}
