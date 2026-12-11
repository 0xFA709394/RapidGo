package client

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBlockedIP(t *testing.T) {
	blocked := []string{"127.0.0.1", "10.0.0.1", "172.16.0.1", "192.168.1.1", "169.254.169.254", "100.64.0.1", "::1", "fc00::1", "fe80::1", "0.0.0.0"}
	for _, value := range blocked {
		if !blockedIP(net.ParseIP(value)) {
			t.Fatalf("%s should be blocked", value)
		}
	}
	for _, value := range []string{"8.8.8.8", "1.1.1.1", "2001:4860:4860::8888"} {
		if blockedIP(net.ParseIP(value)) {
			t.Fatalf("%s should be allowed", value)
		}
	}
}

func TestBlockPrivateNetworks(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer ts.Close()
	blocked, err := New(ts.URL, Options{BlockPrivateNetworks: true})
	if err != nil {
		t.Fatal(err)
	}
	err = blocked.Get(context.Background(), "/", nil)
	if err == nil || !strings.Contains(err.Error(), "blocked private/internal") {
		t.Fatalf("blocked request error = %v", err)
	}
	allowed, err := New(ts.URL, Options{})
	if err != nil {
		t.Fatal(err)
	}
	var result map[string]bool
	if err := allowed.Get(context.Background(), "/", &result); err != nil || !result["ok"] {
		t.Fatalf("allowed request = %+v %v", result, err)
	}
}
