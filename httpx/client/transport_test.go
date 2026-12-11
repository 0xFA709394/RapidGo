package client

import (
	"context"
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestBuildHTTPTransportHardening(t *testing.T) {
	original := &tls.Config{MinVersion: tls.VersionTLS10}
	transport := buildHTTPTransport(Options{
		MaxIdleConnsPerHost: 5,
		IdleConnTimeout:     time.Minute,
		TLSConfig:           original,
	})
	if transport.MaxIdleConnsPerHost != 5 || transport.IdleConnTimeout != time.Minute {
		t.Fatalf("pool = %d/%v", transport.MaxIdleConnsPerHost, transport.IdleConnTimeout)
	}
	if transport.TLSClientConfig.MinVersion != tls.VersionTLS12 {
		t.Fatalf("min tls = %x", transport.TLSClientConfig.MinVersion)
	}
	if original.MinVersion != tls.VersionTLS10 {
		t.Fatal("caller TLS config was mutated")
	}
	safe := SafeTransport(5 * time.Second)
	if safe.Proxy != nil {
		t.Fatal("safe transport should not use environment proxy")
	}
	if safe.TLSClientConfig.MinVersion != tls.VersionTLS12 {
		t.Fatalf("safe transport min tls = %x", safe.TLSClientConfig.MinVersion)
	}
}

func TestClientTLSConfig(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()
	if _, err := New(srv.URL, Options{}); err != nil {
		t.Fatal(err)
	}
	untrusted, _ := New(srv.URL, Options{})
	if err := untrusted.Get(context.Background(), "/", nil); err == nil {
		t.Fatal("self-signed server should fail without custom TLS config")
	}
	trusted, _ := New(srv.URL, Options{TLSConfig: &tls.Config{InsecureSkipVerify: true}})
	var result map[string]bool
	if err := trusted.Get(context.Background(), "/", &result); err != nil || !result["ok"] {
		t.Fatalf("trusted request = %+v %v", result, err)
	}
}
