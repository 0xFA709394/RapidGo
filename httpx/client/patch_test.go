package client_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/rapidgo/rapidgo/httpx/client"
)

func TestClientPatch(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPatch || r.URL.Path != "/users/42" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		var input map[string]string
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil || input["name"] != "alice2" {
			t.Errorf("body = %#v, %v", input, err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"updated":true}`))
	}))
	defer server.Close()
	c, err := client.New(server.URL, client.Options{MaxAttempts: 1})
	if err != nil {
		t.Fatal(err)
	}
	var result map[string]bool
	if err := c.Patch(context.Background(), "/users/42", map[string]string{"name": "alice2"}, &result); err != nil {
		t.Fatal(err)
	}
	if !result["updated"] {
		t.Fatalf("result = %#v", result)
	}
}
