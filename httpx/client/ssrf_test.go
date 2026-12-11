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

func TestAllowedHosts(t *testing.T) {
	policy := OutboundPolicy{AllowedHosts: []string{"example.com", "*.trusted.test"}}
	for _, host := range []string{"example.com", "api.trusted.test", "trusted.test"} {
		if !policy.AllowsHost(host) {
			t.Fatalf("%s should be allowed", host)
		}
	}
	for _, host := range []string{"evil.com", "example.com.evil.com"} {
		if policy.AllowsHost(host) {
			t.Fatalf("%s should be blocked", host)
		}
	}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer ts.Close()
	c, err := New(ts.URL, Options{AllowedHosts: []string{"127.0.0.1"}})
	if err != nil {
		t.Fatal(err)
	}
	var result map[string]bool
	if err := c.Get(context.Background(), "/", &result); err != nil || !result["ok"] {
		t.Fatalf("allowlisted request = %+v %v", result, err)
	}
	blocked, err := New(ts.URL, Options{AllowedHosts: []string{"example.com"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := blocked.Get(context.Background(), "/", nil); err == nil {
		t.Fatal("non-allowlisted host should fail")
	}
}

func TestBlockedHostCallback(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	defer ts.Close()
	var host, reason string
	c, err := New(ts.URL, Options{
		BlockPrivateNetworks: true,
		OnBlocked: func(gotHost, gotReason string) {
			host, reason = gotHost, gotReason
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Get(context.Background(), "/", nil); err == nil {
		t.Fatal("expected blocked request")
	}
	if host != "127.0.0.1" || reason != "private_address" {
		t.Fatalf("callback = %q/%q", host, reason)
	}
}

func TestOutboundPolicyValidate(t *testing.T) {
	valid := OutboundPolicy{AllowedHosts: []string{"example.com", "*.example.com"}}
	if err := valid.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, host := range []string{"", "https://example.com", "example.com/path", "foo*bar.com", "*."} {
		if err := (OutboundPolicy{AllowedHosts: []string{host}}).Validate(); err == nil {
			t.Fatalf("host %q should be invalid", host)
		}
	}
	if _, err := New("http://127.0.0.1:1", Options{AllowedHosts: []string{"https://example.com"}}); err == nil {
		t.Fatal("invalid allowed host should fail client construction")
	}
}
