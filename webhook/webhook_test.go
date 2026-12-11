package webhook_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/webhook"
)

func TestSignAndVerify(t *testing.T) {
	payload := []byte(`{"event":"order.paid","id":42}`)
	signature := webhook.Sign("secret", payload)
	if len(signature) != 64 {
		t.Fatalf("signature = %q", signature)
	}
	for _, signed := range []string{signature, "sha256=" + signature, "v1=" + signature} {
		if err := webhook.Verify("secret", payload, signed); err != nil {
			t.Fatalf("Verify(%q) error = %v", signed, err)
		}
	}
	tampered := signature[:63] + "0"
	if tampered == signature {
		tampered = signature[:63] + "1"
	}
	invalid := []string{"", "abc", strings.Repeat("x", 64), tampered}
	for _, signed := range invalid {
		if err := webhook.Verify("secret", payload, signed); !errors.Is(err, webhook.ErrInvalidSignature) {
			t.Fatalf("Verify(%q) error = %v", signed, err)
		}
	}
	if err := webhook.Verify("wrong", payload, signature); !errors.Is(err, webhook.ErrInvalidSignature) {
		t.Fatalf("wrong secret error = %v", err)
	}
	if err := webhook.Verify("secret", append(payload, 'x'), signature); !errors.Is(err, webhook.ErrInvalidSignature) {
		t.Fatalf("tampered payload error = %v", err)
	}
}

func TestVerifyTimestamp(t *testing.T) {
	payload := []byte("payload")
	now := time.Now()
	for _, timestamp := range []string{strconv.FormatInt(now.Unix(), 10), now.Format(time.RFC3339)} {
		signature := webhook.SignTimestamp("secret", timestamp, payload)
		if err := webhook.VerifyTimestamp("secret", timestamp, payload, signature, time.Minute); err != nil {
			t.Fatalf("VerifyTimestamp(%q) error = %v", timestamp, err)
		}
	}
	old := now.Add(-10 * time.Minute).Format(time.RFC3339)
	oldSignature := webhook.SignTimestamp("secret", old, payload)
	if err := webhook.VerifyTimestamp("secret", old, payload, oldSignature, time.Minute); !errors.Is(err, webhook.ErrTimestampExpired) {
		t.Fatalf("old timestamp error = %v", err)
	}
	future := now.Add(10 * time.Minute).Format(time.RFC3339)
	futureSignature := webhook.SignTimestamp("secret", future, payload)
	if err := webhook.VerifyTimestamp("secret", future, payload, futureSignature, time.Minute); !errors.Is(err, webhook.ErrTimestampExpired) {
		t.Fatalf("future timestamp error = %v", err)
	}
	if err := webhook.VerifyTimestamp("secret", "invalid", payload, "x", time.Minute); !errors.Is(err, webhook.ErrInvalidTimestamp) {
		t.Fatalf("invalid timestamp error = %v", err)
	}
}

func TestHMACMiddlewareRestoresBody(t *testing.T) {
	payload := `{"event":"order.paid"}`
	var received string
	handler := webhook.HMAC("secret", webhook.Options{})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		received = string(body)
		w.WriteHeader(http.StatusAccepted)
	}))
	request := httptest.NewRequest(http.MethodPost, "/webhooks/orders", strings.NewReader(payload))
	request.Header.Set("X-Webhook-Signature", "sha256="+webhook.Sign("secret", []byte(payload)))
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusAccepted || received != payload {
		t.Fatalf("response = %d, body = %q", response.Code, received)
	}
}

func TestHMACMiddlewareRejectsInvalidAndExpiredRequests(t *testing.T) {
	payload := `{"event":"order.paid"}`
	calls := 0
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++ })
	t.Run("invalid signature", func(t *testing.T) {
		handler := webhook.HMAC("secret", webhook.Options{})(next)
		request := httptest.NewRequest(http.MethodPost, "/webhook", strings.NewReader(payload))
		request.Header.Set("X-Webhook-Signature", strings.Repeat("0", 64))
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusUnauthorized || calls != 0 {
			t.Fatalf("response = %d, calls = %d", response.Code, calls)
		}
	})
	t.Run("expired timestamp", func(t *testing.T) {
		handler := webhook.HMAC("secret", webhook.Options{TimestampHeader: "X-Webhook-Timestamp", Tolerance: time.Second})(next)
		timestamp := strconv.FormatInt(time.Now().Add(-time.Hour).Unix(), 10)
		request := httptest.NewRequest(http.MethodPost, "/webhook", strings.NewReader(payload))
		request.Header.Set("X-Webhook-Timestamp", timestamp)
		request.Header.Set("X-Webhook-Signature", webhook.SignTimestamp("secret", timestamp, []byte(payload)))
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusUnauthorized || calls != 0 {
			t.Fatalf("response = %d, calls = %d", response.Code, calls)
		}
	})
}

func TestHMACMiddlewareTimestampSuccessAndBodyLimit(t *testing.T) {
	payload := "payload"
	timestamp := fmt.Sprintf("%d", time.Now().Unix())
	handler := webhook.HMAC("secret", webhook.Options{TimestampHeader: "X-Timestamp", MaxBodyBytes: 7})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	request := httptest.NewRequest(http.MethodPost, "/webhook", strings.NewReader(payload))
	request.Header.Set("X-Timestamp", timestamp)
	request.Header.Set("X-Webhook-Signature", webhook.SignTimestamp("secret", timestamp, []byte(payload)))
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusNoContent {
		t.Fatalf("timestamp response = %d, body = %s", response.Code, response.Body.String())
	}

	limited := webhook.HMAC("secret", webhook.Options{MaxBodyBytes: 4})(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	request = httptest.NewRequest(http.MethodPost, "/webhook", strings.NewReader(payload))
	request.Header.Set("X-Webhook-Signature", webhook.Sign("secret", []byte(payload)))
	response = httptest.NewRecorder()
	limited.ServeHTTP(response, request)
	if response.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("size response = %d", response.Code)
	}
}

func TestSenderBlocksPrivateNetworks(t *testing.T) {
	var hits atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer ts.Close()

	blocked, err := webhook.NewSender(webhook.SenderConfig{
		URL: ts.URL, BlockPrivateNetworks: true, MaxRetries: 0,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := blocked.SendJSON(context.Background(), map[string]string{"x": "1"}); err == nil {
		t.Fatal("private webhook should be blocked")
	}
	if hits.Load() != 0 {
		t.Fatal("blocked webhook reached target")
	}

	allowed, err := webhook.NewSender(webhook.SenderConfig{URL: ts.URL, MaxRetries: 0})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := allowed.SendJSON(context.Background(), map[string]string{"x": "1"}); err != nil {
		t.Fatal(err)
	}
	if hits.Load() != 1 {
		t.Fatalf("allowed hits = %d", hits.Load())
	}

	if _, err := webhook.NewSender(webhook.SenderConfig{
		URL: ts.URL, BlockPrivateNetworks: true, HTTPClient: &http.Client{},
	}); err == nil {
		t.Fatal("custom client with SSRF blocking should be rejected")
	}
}

func TestSenderAllowedHosts(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer ts.Close()
	sender, err := webhook.NewSender(webhook.SenderConfig{
		URL: ts.URL, AllowedHosts: []string{"127.0.0.1"}, MaxRetries: 0,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sender.SendJSON(context.Background(), map[string]string{"x": "1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := webhook.NewSender(webhook.SenderConfig{
		URL: ts.URL, AllowedHosts: []string{"example.com"},
	}); err == nil {
		t.Fatal("non-allowlisted webhook host should fail")
	}
	if _, err := webhook.NewSender(webhook.SenderConfig{
		URL: ts.URL, AllowedHosts: []string{"127.0.0.1"}, HTTPClient: &http.Client{},
	}); err == nil {
		t.Fatal("custom client with allowlist should be rejected")
	}
}

func TestSenderHonorsRetryAfter(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "1")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()
	sender, err := webhook.NewSender(webhook.SenderConfig{
		URL: srv.URL, MaxRetries: 1, RetryBackoff: time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := sender.SendJSON(ctx, map[string]string{"x": "1"}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, want context deadline while honoring Retry-After", err)
	}
}

func TestSenderBlockedHostCallback(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	defer ts.Close()
	var host, reason string
	sender, err := webhook.NewSender(webhook.SenderConfig{
		URL: ts.URL, BlockPrivateNetworks: true,
		OnBlocked: func(gotHost, gotReason string) { host, reason = gotHost, gotReason },
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sender.SendJSON(context.Background(), map[string]string{"x": "1"}); err == nil {
		t.Fatal("expected blocked webhook")
	}
	if host != "127.0.0.1" || reason != "private_address" {
		t.Fatalf("callback = %q/%q", host, reason)
	}
}

func TestSenderRejectsInvalidAllowedHost(t *testing.T) {
	if _, err := webhook.NewSender(webhook.SenderConfig{URL: "https://example.com", AllowedHosts: []string{"https://example.com"}}); err == nil {
		t.Fatal("invalid allowed host should fail")
	}
}
