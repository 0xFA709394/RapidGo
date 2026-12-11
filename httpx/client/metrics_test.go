package client_test

import (
	"context"
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rapidgo/rapidgo/httpx/client"
	"github.com/rapidgo/rapidgo/metrics"
)

func TestClientMetrics(t *testing.T) {
	m := metrics.New("test")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/fail" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()
	c, err := client.New(srv.URL, client.Options{
		Name: "downstream", Metrics: m, MaxAttempts: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	var result map[string]bool
	if err := c.Get(context.Background(), "/", &result); err != nil || !result["ok"] {
		t.Fatalf("get = %+v %v", result, err)
	}
	if err := c.Get(context.Background(), "/fail", nil); err == nil {
		t.Fatal("expected failure")
	}
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := rec.Body.String()
	if !strings.Contains(body, `test_http_client_requests_total{client="downstream",method="GET",status="200"} 1`) {
		t.Fatalf("success metric missing:\n%s", body)
	}
	if !strings.Contains(body, `test_http_client_requests_total{client="downstream",method="GET",status="500"} 1`) {
		t.Fatalf("failure metric missing:\n%s", body)
	}
	if !strings.Contains(body, `test_http_client_response_bytes_count{client="downstream"} 2`) {
		t.Fatalf("response size metric missing:\n%s", body)
	}
	if !strings.Contains(body, `test_http_client_request_bytes_count{client="downstream"} 2`) {
		t.Fatalf("request size metric missing:\n%s", body)
	}
}

func TestClientConnectionReuseMetrics(t *testing.T) {
	m := metrics.New("test")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()
	c, err := client.New(srv.URL, client.Options{Name: "downstream", Metrics: m, MaxAttempts: 1})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		var result map[string]bool
		if err := c.Get(context.Background(), "/", &result); err != nil {
			t.Fatal(err)
		}
	}
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := rec.Body.String()
	if !strings.Contains(body, `test_http_client_connections_total{client="downstream",state="new"} 1`) {
		t.Fatalf("new connection metric missing:\n%s", body)
	}
	if !strings.Contains(body, `test_http_client_connections_total{client="downstream",state="reused"} 1`) {
		t.Fatalf("reused connection metric missing:\n%s", body)
	}
}

func TestClientPhaseMetrics(t *testing.T) {
	m := metrics.New("test")
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()
	c, err := client.New(srv.URL, client.Options{
		Name:        "downstream",
		Metrics:     m,
		TLSConfig:   &tls.Config{InsecureSkipVerify: true},
		MaxAttempts: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	var result map[string]bool
	if err := c.Get(context.Background(), "/", &result); err != nil || !result["ok"] {
		t.Fatalf("get = %+v %v", result, err)
	}
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := rec.Body.String()
	for _, phase := range []string{"connect", "tls"} {
		if !strings.Contains(body, `test_http_client_phase_duration_seconds_count{client="downstream",phase="`+phase+`"} 1`) {
			t.Fatalf("phase %s metric missing:\n%s", phase, body)
		}
	}
}
