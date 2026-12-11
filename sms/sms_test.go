package sms

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/metrics"
)

func TestNormalizePhone(t *testing.T) {
	ok := map[string]string{
		"13800138000":         "+8613800138000",
		"+86 138-0013-8000":   "+8613800138000",
		"008613800138000":     "+8613800138000",
		"(415) 555-2671":      "+4155552671",
		"+1 (415) 555-2671":   "+14155552671",
		"  +44 20 7946 0958 ": "+442079460958",
	}
	for input, want := range ok {
		got, err := NormalizePhone(input)
		if err != nil || got != want {
			t.Fatalf("NormalizePhone(%q) = %q, %v; want %q", input, got, err, want)
		}
	}
	for _, input := range []string{"", "abc", "123", "+123456", "1234567890123456", "1380013800a"} {
		if _, err := NormalizePhone(input); !errors.Is(err, ErrInvalidPhone) {
			t.Fatalf("NormalizePhone(%q) error = %v", input, err)
		}
	}
}

func TestMaskPhone(t *testing.T) {
	cases := map[string]string{
		"13800138000":    "138****8000",
		"+8613800138000": "138****8000",
		"+14155552671":   "+141****2671",
		"invalid":        "",
	}
	for input, want := range cases {
		if got := MaskPhone(input); got != want {
			t.Fatalf("MaskPhone(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestMemorySender(t *testing.T) {
	s := NewMemorySender()
	if _, err := s.Send(context.Background(), Message{To: "13800138000"}); !errors.Is(err, ErrInvalidMessage) {
		t.Fatalf("empty message error = %v", err)
	}
	res, err := s.Send(context.Background(), Message{
		To:       "138 0013 8000",
		Template: "SMS_1",
		Params:   map[string]string{"code": "1234"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.MessageID == "" || res.Provider != "memory" {
		t.Fatalf("result = %+v", res)
	}
	last, ok := s.Last()
	if !ok || last.To != "+8613800138000" || last.Params["code"] != "1234" {
		t.Fatalf("last = %+v", last)
	}
	msgs := s.Messages()
	msgs[0].Params["code"] = "changed"
	if again, _ := s.Last(); again.Params["code"] != "1234" {
		t.Fatal("Messages must return a copy")
	}

	s.Fail(errors.New("boom"))
	if _, err := s.Send(context.Background(), Message{To: "13800138000", Content: "hi"}); err == nil {
		t.Fatal("expected injected failure")
	}
	s.Fail(nil)
	if _, err := s.Send(context.Background(), Message{To: "13800138000", Content: "hi"}); err != nil {
		t.Fatal(err)
	}
}

func TestMessageValidation(t *testing.T) {
	s := NewMemorySender()
	if _, err := s.Send(context.Background(), Message{To: "13800138000", Content: strings.Repeat("x", 501)}); !errors.Is(err, ErrInvalidMessage) {
		t.Fatalf("long content error = %v", err)
	}
	if _, err := s.Send(context.Background(), Message{To: "13800138000", Template: "t", Params: map[string]string{"": "v"}}); !errors.Is(err, ErrInvalidMessage) {
		t.Fatalf("empty param key error = %v", err)
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.Send(canceled, Message{To: "13800138000", Content: "hi"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled error = %v", err)
	}
}

func TestWebhookSender(t *testing.T) {
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ = io.ReadAll(r.Body)
		if got := r.Header.Get("Content-Type"); got != "application/json" {
			t.Errorf("content type = %q", got)
		}
		ts := r.Header.Get("X-SMS-Timestamp")
		if ts == "" {
			t.Error("missing timestamp")
		}
		mac := hmac.New(sha256.New, []byte("secret"))
		mac.Write([]byte(ts))
		mac.Write([]byte("\n"))
		mac.Write(body)
		if got, want := r.Header.Get("X-SMS-Signature"), hex.EncodeToString(mac.Sum(nil)); got != want {
			t.Errorf("signature = %q, want %q", got, want)
		}
		w.Header().Set("X-Message-ID", "msg-1")
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	s, err := NewWebhookSender(WebhookConfig{URL: srv.URL, Secret: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	res, err := s.Send(context.Background(), Message{
		To:        "13800138000",
		Template:  "SMS_1",
		Params:    map[string]string{"code": "1234"},
		RequestID: "req-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.MessageID != "msg-1" || res.Provider != "webhook" || res.RequestID != "req-1" {
		t.Fatalf("result = %+v", res)
	}
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatal(err)
	}
	if payload["to"] != "+8613800138000" || payload["template"] != "SMS_1" {
		t.Fatalf("payload = %v", payload)
	}
}

func TestWebhookRetryAndFailure(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := attempts.Add(1)
		if n < 3 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"message_id":"m3"}`))
	}))
	defer srv.Close()

	s, err := NewWebhookSender(WebhookConfig{URL: srv.URL, MaxRetries: 2, RetryBackoff: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	res, err := s.Send(context.Background(), Message{To: "13800138000", Content: "hi"})
	if err != nil {
		t.Fatal(err)
	}
	if res.MessageID != "m3" || attempts.Load() != 3 {
		t.Fatalf("res = %+v, attempts = %d", res, attempts.Load())
	}

	attempts.Store(0)
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"bad"}`))
	}))
	defer bad.Close()
	s2, _ := NewWebhookSender(WebhookConfig{URL: bad.URL, MaxRetries: 3, RetryBackoff: time.Millisecond})
	_, err = s2.Send(context.Background(), Message{To: "13800138000", Content: "hi"})
	var pe *ProviderError
	if !errors.As(err, &pe) || pe.Status != http.StatusBadRequest || pe.Code != "400" {
		t.Fatalf("error = %#v", err)
	}
	if attempts.Load() != 1 {
		t.Fatalf("4xx should not retry, attempts = %d", attempts.Load())
	}
}

func TestWebhookConfigValidation(t *testing.T) {
	for _, cfg := range []WebhookConfig{
		{},
		{URL: "ftp://example.com"},
		{URL: "http://example.com", MaxRetries: -1},
	} {
		if _, err := NewWebhookSender(cfg); err == nil {
			t.Fatalf("config %+v should fail", cfg)
		}
	}
}

func TestAliyunSenderSignature(t *testing.T) {
	// 固定参数对应的签名由独立实现计算，验证 percentEncode / 排序 / HMAC 规则。
	const wantSignature = "I3dB0ouMx4z4CZnaLiLBoIhF1Xs="
	var gotQuery map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("method = %s", r.Method)
		}
		q := r.URL.Query()
		gotQuery = map[string]string{
			"AccessKeyId":    q.Get("AccessKeyId"),
			"Action":         q.Get("Action"),
			"PhoneNumbers":   q.Get("PhoneNumbers"),
			"RegionId":       q.Get("RegionId"),
			"SignName":       q.Get("SignName"),
			"Signature":      q.Get("Signature"),
			"SignatureNonce": q.Get("SignatureNonce"),
			"TemplateCode":   q.Get("TemplateCode"),
			"TemplateParam":  q.Get("TemplateParam"),
			"Timestamp":      q.Get("Timestamp"),
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"Code":"OK","Message":"OK","RequestId":"req-1","BizId":"biz-1"}`))
	}))
	defer srv.Close()

	s, err := NewAliyunSender(AliyunConfig{
		AccessKeyID:     "test-key",
		AccessKeySecret: "test-secret",
		Endpoint:        srv.URL,
		SignName:        "测试签名",
		TemplateCode:    "SMS_123456",
		Now:             func() time.Time { return time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC) },
		Nonce:           func() string { return "fixed-nonce" },
	})
	if err != nil {
		t.Fatal(err)
	}
	res, err := s.Send(context.Background(), Message{
		To:     "13800138000",
		Params: map[string]string{"code": "1234"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.MessageID != "biz-1" || res.RequestID != "req-1" || res.Provider != "aliyun" {
		t.Fatalf("result = %+v", res)
	}
	if gotQuery["Signature"] != wantSignature {
		t.Fatalf("signature = %q, want %q (query=%v)", gotQuery["Signature"], wantSignature, gotQuery)
	}
	if gotQuery["PhoneNumbers"] != "13800138000" || gotQuery["SignName"] != "测试签名" ||
		gotQuery["TemplateCode"] != "SMS_123456" || gotQuery["Timestamp"] != "2024-01-01T00:00:00Z" ||
		gotQuery["SignatureNonce"] != "fixed-nonce" || gotQuery["TemplateParam"] != `{"code":"1234"}` {
		t.Fatalf("query = %v", gotQuery)
	}
}

func TestAliyunSenderErrors(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"Code":"InternalError","Message":"boom"}`))
	}))
	defer srv.Close()
	s, _ := NewAliyunSender(AliyunConfig{
		AccessKeyID: "id", AccessKeySecret: "secret", Endpoint: srv.URL,
		SignName: "sign", TemplateCode: "tpl",
		MaxRetries: 1, RetryBackoff: time.Millisecond,
	})
	_, err := s.Send(context.Background(), Message{To: "13800138000"})
	var pe *ProviderError
	if !errors.As(err, &pe) || pe.Provider != "aliyun" || pe.Status != http.StatusInternalServerError {
		t.Fatalf("error = %#v", err)
	}
	if attempts.Load() != 2 {
		t.Fatalf("attempts = %d", attempts.Load())
	}

	// 业务错误不重试。
	attempts.Store(0)
	biz := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		_, _ = w.Write([]byte(`{"Code":"isv.BUSINESS_LIMIT_CONTROL","Message":"limit"}`))
	}))
	defer biz.Close()
	s2, _ := NewAliyunSender(AliyunConfig{
		AccessKeyID: "id", AccessKeySecret: "secret", Endpoint: biz.URL,
		SignName: "sign", TemplateCode: "tpl", MaxRetries: 3,
	})
	_, err = s2.Send(context.Background(), Message{To: "13800138000"})
	if !errors.As(err, &pe) || pe.Code != "isv.BUSINESS_LIMIT_CONTROL" {
		t.Fatalf("error = %#v", err)
	}
	if attempts.Load() != 1 {
		t.Fatalf("business error retried: %d", attempts.Load())
	}
}

func TestAliyunValidation(t *testing.T) {
	if _, err := NewAliyunSender(AliyunConfig{}); err == nil {
		t.Fatal("missing access key should fail")
	}
	if _, err := NewAliyunSender(AliyunConfig{AccessKeyID: "id", AccessKeySecret: "s", Endpoint: "ftp://x"}); err == nil {
		t.Fatal("bad endpoint should fail")
	}
	if _, err := NewAliyunSender(AliyunConfig{AccessKeyID: "id", AccessKeySecret: "s", MaxRetries: -1}); err == nil {
		t.Fatal("negative retries should fail")
	}
	// 使用不可达端点，确保在发起网络请求前就被参数校验拦截。
	s, err := NewAliyunSender(AliyunConfig{
		AccessKeyID: "id", AccessKeySecret: "s", Endpoint: "http://127.0.0.1:1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Send(context.Background(), Message{To: "13800138000", Content: "hi"}); !errors.Is(err, ErrInvalidMessage) {
		t.Fatalf("missing sign error = %v", err)
	}
	signOnly, err := NewAliyunSender(AliyunConfig{
		AccessKeyID: "id", AccessKeySecret: "s", Endpoint: "http://127.0.0.1:1", SignName: "sign",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := signOnly.Send(context.Background(), Message{To: "13800138000", Content: "hi"}); !errors.Is(err, ErrInvalidMessage) {
		t.Fatalf("missing template error = %v", err)
	}
}

func TestWebhookBlocksPrivateNetworks(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	sender, err := NewWebhookSender(WebhookConfig{URL: srv.URL, BlockPrivateNetworks: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sender.Send(context.Background(), Message{To: "+8613800138000", Content: "hello"}); err == nil {
		t.Fatal("private SMS gateway should be blocked")
	}
	if hits.Load() != 0 {
		t.Fatal("blocked SMS gateway was reached")
	}
	if _, err := NewWebhookSender(WebhookConfig{URL: srv.URL, BlockPrivateNetworks: true,
		Client: &http.Client{}}); err == nil {
		t.Fatal("custom client with SSRF blocking should be rejected")
	}
}

func TestWebhookAllowedHosts(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	sender, err := NewWebhookSender(WebhookConfig{URL: srv.URL, AllowedHosts: []string{"127.0.0.1"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sender.Send(context.Background(), Message{To: "+8613800138000", Content: "hi"}); err != nil {
		t.Fatal(err)
	}
	if _, err := NewWebhookSender(WebhookConfig{URL: srv.URL, AllowedHosts: []string{"example.com"}}); err == nil {
		t.Fatal("non-allowlisted SMS host should fail")
	}
}

func TestWebhookBlockedCallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	defer srv.Close()
	var host, reason string
	sender, err := NewWebhookSender(WebhookConfig{
		URL: srv.URL, BlockPrivateNetworks: true,
		OnBlocked: func(gotHost, gotReason string) { host, reason = gotHost, gotReason },
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sender.Send(context.Background(), Message{To: "+8613800138000", Content: "hi"}); err == nil {
		t.Fatal("expected blocked sms webhook")
	}
	if host != "127.0.0.1" || reason != "private_address" {
		t.Fatalf("callback = %q/%q", host, reason)
	}
}

func TestWebhookRejectsInvalidAllowedHost(t *testing.T) {
	if _, err := NewWebhookSender(WebhookConfig{URL: "https://example.com", AllowedHosts: []string{"https://example.com"}}); err == nil {
		t.Fatal("invalid allowed host should fail")
	}
}

func TestSMSMetrics(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	registry := metrics.New("test")
	sender, err := NewWebhookSender(WebhookConfig{URL: srv.URL, Metrics: registry})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sender.Send(context.Background(), Message{To: "+8613800138000", Content: "hi"}); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	registry.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := rec.Body.String()
	if !strings.Contains(body, `test_sms_deliveries_total{provider="webhook",result="ok"} 1`) {
		t.Fatalf("sms metrics missing:\n%s", body)
	}
}

func TestSMSErrorReasonMetric(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	registry := metrics.New("test")
	sender, err := NewWebhookSender(WebhookConfig{URL: srv.URL, Metrics: registry, MaxRetries: 0})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sender.Send(context.Background(), Message{To: "+8613800138000", Content: "hi"}); err == nil {
		t.Fatal("expected failure")
	}
	rec := httptest.NewRecorder()
	registry.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if !strings.Contains(rec.Body.String(), `test_sms_errors_total{provider="webhook",reason="http_5xx"} 1`) {
		t.Fatalf("error reason metric missing:\n%s", rec.Body.String())
	}
}
