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
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func tencentSignature(t *testing.T, body []byte, host, timestamp, secret string) string {
	t.Helper()
	date := time.Unix(parseInt(t, timestamp), 0).UTC().Format("2006-01-02")
	canonicalHeaders := "content-type:application/json; charset=utf-8\nhost:" + host + "\n"
	canonical := "POST\n/\n\n" + canonicalHeaders + "\n" + "content-type;host" + "\n" + testSHA256(body)
	stringToSign := "TC3-HMAC-SHA256\n" + timestamp + "\n" + date + "/sms/tc3_request\n" + testSHA256([]byte(canonical))
	secretDate := testHMAC([]byte("TC3"+secret), date)
	secretService := testHMAC(secretDate, "sms")
	secretSigning := testHMAC(secretService, "tc3_request")
	return hex.EncodeToString(testHMAC(secretSigning, stringToSign))
}

func parseInt(t *testing.T, value string) int64 {
	t.Helper()
	n, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func testSHA256(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func testHMAC(key []byte, value string) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(value))
	return mac.Sum(nil)
}

func TestTencentSender(t *testing.T) {
	now := time.Unix(1700000000, 0).UTC()
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(data, &body)
		if r.Header.Get("X-TC-Action") != "SendSms" || r.Header.Get("X-TC-Version") != "2021-01-11" ||
			r.Header.Get("X-TC-Timestamp") != "1700000000" || r.Header.Get("X-TC-Region") != "ap-guangzhou" {
			t.Errorf("headers = %v", r.Header)
		}
		expected := tencentSignature(t, data, r.Host, r.Header.Get("X-TC-Timestamp"), "secret-key")
		if !strings.Contains(r.Header.Get("Authorization"), "Signature="+expected) {
			t.Errorf("authorization = %q expected %s", r.Header.Get("Authorization"), expected)
		}
		_, _ = w.Write([]byte(`{"Response":{"SendStatusSet":[{"SerialNo":"serial-1","PhoneNumber":"+8613800138000","Code":"Ok","Message":"send success"}],"RequestId":"req-1"}}`))
	}))
	defer srv.Close()
	sender, err := NewTencentSender(TencentConfig{
		SecretID: "secret-id", SecretKey: "secret-key", SdkAppID: "1400000000",
		SignName: "签名", TemplateID: "tpl-1", Endpoint: srv.URL,
		HTTPClient: srv.Client(), Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := sender.Send(context.Background(), Message{
		To: "13800138000", Params: map[string]string{"1": "1234", "2": "5"}, RequestID: "ctx-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.MessageID != "serial-1" || result.RequestID != "req-1" || result.Provider != "tencent" {
		t.Fatalf("result = %+v", result)
	}
	if body["SmsSdkAppId"] != "1400000000" || body["SignName"] != "签名" || body["TemplateId"] != "tpl-1" || body["SessionContext"] != "ctx-1" {
		t.Fatalf("body = %v", body)
	}
	phones, _ := body["PhoneNumberSet"].([]any)
	if len(phones) != 1 || phones[0] != "+8613800138000" {
		t.Fatalf("phones = %v", body["PhoneNumberSet"])
	}
	params, _ := body["TemplateParamSet"].([]any)
	if len(params) != 2 || params[0] != "1234" || params[1] != "5" {
		t.Fatalf("params = %v", body["TemplateParamSet"])
	}
}

func TestTencentTemplateParamsOrder(t *testing.T) {
	msg := Message{Params: map[string]string{"2": "b", "1": "a"}}
	if params := tencentTemplateParams(msg); len(params) != 2 || params[0] != "a" {
		t.Fatalf("params = %v", params)
	}
	msg.TemplateParams = []string{"x", "y"}
	if params := tencentTemplateParams(msg); params[0] != "x" {
		t.Fatalf("ordered params = %v", params)
	}
}

func TestTencentProviderErrorAndRetry(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"Response":{"Error":{"Code":"InternalError","Message":"try later"}}}`))
			return
		}
		_, _ = w.Write([]byte(`{"Response":{"SendStatusSet":[{"SerialNo":"s2","Code":"Ok","Message":"ok"}],"RequestId":"r2"}}`))
	}))
	defer srv.Close()
	sender, _ := NewTencentSender(TencentConfig{
		SecretID: "id", SecretKey: "key", SdkAppID: "1", SignName: "s", TemplateID: "t",
		Endpoint: srv.URL, HTTPClient: srv.Client(), MaxRetries: 1, RetryBackoff: time.Millisecond,
	})
	if _, err := sender.Send(context.Background(), Message{To: "13800138000"}); err != nil || calls.Load() != 2 {
		t.Fatalf("retry err=%v calls=%d", err, calls.Load())
	}

	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"Response":{"Error":{"Code":"LimitExceeded.PhoneNumberDailyLimit","Message":"daily limit"}}}`))
	}))
	defer bad.Close()
	sender, _ = NewTencentSender(TencentConfig{
		SecretID: "id", SecretKey: "key", SdkAppID: "1", SignName: "s", TemplateID: "t",
		Endpoint: bad.URL, HTTPClient: bad.Client(),
	})
	_, err := sender.Send(context.Background(), Message{To: "13800138000"})
	var providerErr *ProviderError
	if !errors.As(err, &providerErr) || providerErr.Code != "LimitExceeded.PhoneNumberDailyLimit" {
		t.Fatalf("provider = %v", err)
	}
}

func TestTencentValidation(t *testing.T) {
	if _, err := NewTencentSender(TencentConfig{}); err == nil {
		t.Fatal("missing config should fail")
	}
	if _, err := NewTencentSender(TencentConfig{SecretID: "i", SecretKey: "k", SdkAppID: "1", Endpoint: "ftp://x"}); err == nil {
		t.Fatal("bad endpoint should fail")
	}
	sender, _ := NewTencentSender(TencentConfig{SecretID: "i", SecretKey: "k", SdkAppID: "1", Endpoint: "http://127.0.0.1:1"})
	if _, err := sender.Send(context.Background(), Message{To: "bad"}); !errors.Is(err, ErrInvalidPhone) {
		t.Fatalf("bad phone = %v", err)
	}
	if _, err := sender.Send(context.Background(), Message{To: "13800138000", Content: "hello"}); !errors.Is(err, ErrInvalidMessage) {
		t.Fatalf("content only = %v", err)
	}
}
