package webhook

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestSenderSignsAndSends(t *testing.T) {
	var (
		body    []byte
		id      string
		ts      string
		sig     string
		custom  string
		ua      string
		reqType string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ = io.ReadAll(r.Body)
		id = r.Header.Get("X-Webhook-ID")
		ts = r.Header.Get("X-Webhook-Timestamp")
		sig = r.Header.Get("X-Webhook-Signature")
		custom = r.Header.Get("X-Custom")
		ua = r.Header.Get("User-Agent")
		reqType = r.Header.Get("Content-Type")
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()

	sender, err := NewSender(SenderConfig{
		URL: srv.URL, Secret: "secret",
		Headers: map[string]string{"X-Custom": "v", "X-Webhook-ID": "should-be-overridden"},
	})
	if err != nil {
		t.Fatal(err)
	}
	payload := map[string]string{"event": "order.paid", "order_id": "o-1"}
	delivery, err := sender.SendJSON(context.Background(), payload)
	if err != nil {
		t.Fatal(err)
	}
	if delivery.Status != http.StatusCreated || delivery.Attempts != 1 || delivery.ID == "" {
		t.Fatalf("delivery = %+v", delivery)
	}
	if id == "" || id != delivery.ID || id == "should-be-overridden" {
		t.Fatalf("id header = %q, delivery = %q", id, delivery.ID)
	}
	if ts != strconv.FormatInt(delivery.Timestamp.Unix(), 10) {
		t.Fatalf("timestamp = %q, delivery = %v", ts, delivery.Timestamp)
	}
	if ts == "" || sig != SignTimestamp("secret", ts, body) {
		t.Fatalf("signature = %q ts = %q body = %s", sig, ts, body)
	}
	if custom != "v" || reqType != "application/json" || ua != "RapidGo-Webhook" {
		t.Fatalf("headers custom=%q content-type=%q ua=%q", custom, reqType, ua)
	}
	var decoded map[string]string
	if err := json.Unmarshal(body, &decoded); err != nil || decoded["event"] != "order.paid" {
		t.Fatalf("body = %s, %v", body, err)
	}
}

func TestSenderRetriesWithSameID(t *testing.T) {
	var attempts atomic.Int32
	ids := make(chan string, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := attempts.Add(1)
		ids <- r.Header.Get("X-Webhook-ID")
		if n < 3 {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("retry"))
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	sender, err := NewSender(SenderConfig{URL: srv.URL, MaxRetries: 2, RetryBackoff: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	delivery, err := sender.SendBytes(context.Background(), []byte(`{"x":1}`))
	if err != nil {
		t.Fatal(err)
	}
	close(ids)
	if delivery.Attempts != 3 || attempts.Load() != 3 {
		t.Fatalf("delivery = %+v attempts = %d", delivery, attempts.Load())
	}
	first := ""
	for id := range ids {
		if first == "" {
			first = id
		}
		if id == "" || id != first {
			t.Fatalf("id changed across retries: %q vs %q", id, first)
		}
	}
}

func TestSenderRejects4xxWithoutRetry(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte("invalid payload"))
	}))
	defer srv.Close()
	sender, _ := NewSender(SenderConfig{URL: srv.URL, MaxRetries: 3, RetryBackoff: time.Millisecond})
	_, err := sender.SendBytes(context.Background(), []byte("bad"))
	var de *DeliveryError
	if !errors.As(err, &de) || de.Status != http.StatusBadRequest || de.Attempts != 1 || !strings.Contains(de.Body, "invalid") {
		t.Fatalf("error = %#v", err)
	}
	if !errors.Is(err, ErrRejected) {
		t.Fatal("error should wrap ErrRejected")
	}
	if attempts.Load() != 1 {
		t.Fatalf("4xx retried %d times", attempts.Load())
	}
}

func TestSenderNetworkError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	target := srv.URL
	srv.Close()
	sender, _ := NewSender(SenderConfig{URL: target, MaxRetries: 1, RetryBackoff: time.Millisecond})
	_, err := sender.SendBytes(context.Background(), []byte("{}"))
	var de *DeliveryError
	if !errors.As(err, &de) || de.Status != 0 || de.Err == nil {
		t.Fatalf("error = %#v", err)
	}
	if errors.Is(err, ErrRejected) {
		t.Fatal("network error must not be ErrRejected")
	}
}

func TestSenderNoSecret(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Webhook-Signature") != "" || r.Header.Get("X-Webhook-Timestamp") != "" {
			t.Error("secret-less sender must not sign")
		}
		if r.Header.Get("X-Webhook-ID") == "" {
			t.Error("id header missing")
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	sender, err := NewSender(SenderConfig{URL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sender.SendJSON(context.Background(), struct{ A int }{1}); err != nil {
		t.Fatal(err)
	}
}

func TestSenderErrorsAndValidation(t *testing.T) {
	for _, cfg := range []SenderConfig{
		{},
		{URL: "ftp://x"},
		{URL: "http://x", MaxRetries: -1},
		{URL: "http://x", ContentType: "bad/"},
	} {
		if _, err := NewSender(cfg); err == nil {
			t.Fatalf("config %+v should fail", cfg)
		}
	}
	sender, _ := NewSender(SenderConfig{URL: "http://127.0.0.1:1", MaxRetries: 1, RetryBackoff: time.Millisecond})
	if _, err := sender.SendJSON(context.Background(), math.Inf(1)); err == nil {
		t.Fatal("unmarshalable payload should fail")
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := sender.SendBytes(canceled, []byte("{}")); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled = %v", err)
	}
}

func TestSenderCustomHeaders(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Event-ID") == "" || r.Header.Get("X-Timestamp") == "" {
			t.Error("custom headers missing")
		}
		if r.Header.Get("X-Webhook-Signature") != "" {
			t.Error("default signature header should not be set when custom names are used")
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	sender, err := NewSender(SenderConfig{
		URL: srv.URL, Secret: "s",
		IDHeader: "X-Event-ID", TimestampHeader: "X-Timestamp", SignatureHeader: "X-Signature",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sender.SendBytes(context.Background(), []byte("{}")); err != nil {
		t.Fatal(err)
	}
}
