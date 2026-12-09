package client_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/httpx/client"
)

func TestClientRawBodyAndResponseReplayOnRetry(t *testing.T) {
	var mu sync.Mutex
	var bodies []string
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(body))
		calls++
		call := calls
		mu.Unlock()
		if r.Header.Get("Content-Type") != "application/xml" || r.Header.Get("Accept") != "*/*" {
			t.Errorf("headers = %#v", r.Header)
		}
		if call == 1 {
			http.Error(w, "temporary", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/xml")
		_, _ = w.Write([]byte("<response>ok</response>"))
	}))
	defer server.Close()
	c, err := client.New(server.URL, client.Options{
		MaxAttempts: 3, InitialBackoff: time.Millisecond, MaxBackoff: time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	data, err := c.DoRaw(context.Background(), client.Request{
		Method:  http.MethodPut,
		Header:  http.Header{"Content-Type": []string{"application/xml"}},
		RawBody: []byte("<request>value</request>"),
	})
	if err != nil || string(data) != "<response>ok</response>" {
		t.Fatalf("DoRaw() = %q, %v", data, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if calls != 2 || len(bodies) != 2 || bodies[0] != bodies[1] || bodies[0] != "<request>value</request>" {
		t.Fatalf("calls = %d, bodies = %#v", calls, bodies)
	}
}

func TestClientPostForm(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" {
			t.Errorf("Content-Type = %q", r.Header.Get("Content-Type"))
		}
		if err := r.ParseForm(); err != nil || r.PostForm.Get("name") != "alice" || r.PostForm.Get("role") != "admin" {
			t.Errorf("form = %#v, %v", r.PostForm, err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"saved":true}`))
	}))
	defer server.Close()
	c, err := client.New(server.URL, client.Options{MaxAttempts: 1})
	if err != nil {
		t.Fatal(err)
	}
	var result map[string]bool
	err = c.PostForm(context.Background(), "/users", url.Values{
		"name": []string{"alice"}, "role": []string{"admin"},
	}, &result)
	if err != nil || !result["saved"] {
		t.Fatalf("PostForm() = %#v, %v", result, err)
	}
}

func TestClientRejectsJSONAndRawBodyTogether(t *testing.T) {
	c, err := client.New("http://example.com", client.Options{MaxAttempts: 1})
	if err != nil {
		t.Fatal(err)
	}
	err = c.Do(context.Background(), client.Request{
		Body: map[string]string{"name": "alice"}, RawBody: []byte("raw"),
	}, nil)
	if err == nil {
		t.Fatal("expected mutually exclusive body error")
	}
}
