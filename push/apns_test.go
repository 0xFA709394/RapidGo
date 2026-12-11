package push

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func apnsTestKey(t *testing.T) (string, *ecdsa.PublicKey) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	pemKey := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	return string(pemKey), &key.PublicKey
}

func verifyAPNsJWT(t *testing.T, auth string, pub *ecdsa.PublicKey, teamID, keyID string) {
	t.Helper()
	if !strings.HasPrefix(auth, "bearer ") {
		t.Fatalf("authorization = %q", auth)
	}
	parts := strings.Split(strings.TrimPrefix(auth, "bearer "), ".")
	if len(parts) != 3 {
		t.Fatalf("jwt parts = %d", len(parts))
	}
	headerJSON, _ := base64.RawURLEncoding.DecodeString(parts[0])
	claimsJSON, _ := base64.RawURLEncoding.DecodeString(parts[1])
	var header, claims map[string]any
	_ = json.Unmarshal(headerJSON, &header)
	_ = json.Unmarshal(claimsJSON, &claims)
	if header["alg"] != "ES256" || header["kid"] != keyID {
		t.Fatalf("header = %v", header)
	}
	if claims["iss"] != teamID {
		t.Fatalf("claims = %v", claims)
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	sig, _ := base64.RawURLEncoding.DecodeString(parts[2])
	if len(sig) != 64 {
		t.Fatalf("signature length = %d", len(sig))
	}
	r := new(big.Int).SetBytes(sig[:32])
	s := new(big.Int).SetBytes(sig[32:])
	if !ecdsa.Verify(pub, digest[:], r, s) {
		t.Fatal("jwt signature invalid")
	}
}

func newAPNsTestServer(t *testing.T, pub *ecdsa.PublicKey, handler func(http.ResponseWriter, *http.Request)) *httptest.Server {
	t.Helper()
	srv := httptest.NewUnstartedServer(http.HandlerFunc(handler))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv
}

func TestAPNsSend(t *testing.T) {
	keyPEM, pub := apnsTestKey(t)
	var (
		authHeader string
		pushed     map[string]any
	)
	srv := newAPNsTestServer(t, pub, func(w http.ResponseWriter, r *http.Request) {
		authHeader = r.Header.Get("Authorization")
		verifyAPNsJWT(t, authHeader, pub, "TEAMID1234", "KEYID12345")
		if r.URL.Path != "/3/device/device-token" {
			t.Errorf("path = %s", r.URL.Path)
		}
		if r.Header.Get("apns-topic") != "com.example.app" {
			t.Errorf("topic = %q", r.Header.Get("apns-topic"))
		}
		if r.Header.Get("apns-push-type") != "alert" || r.Header.Get("apns-priority") != "10" {
			t.Errorf("push headers = %q %q", r.Header.Get("apns-push-type"), r.Header.Get("apns-priority"))
		}
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &pushed)
		w.Header().Set("apns-id", "apns-1")
		w.WriteHeader(http.StatusOK)
	})
	now := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	sender, err := NewAPNs(APNsConfig{
		KeyID: "KEYID12345", TeamID: "TEAMID1234", Topic: "com.example.app",
		PrivateKeyPEM: keyPEM, Endpoint: srv.URL, HTTPClient: srv.Client(),
		Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	badge := 2
	res, err := sender.Send(context.Background(), Message{
		Token: "device-token", Title: "标题", Body: "内容",
		Data: map[string]string{"order_id": "o-1"}, Sound: "default", Badge: &badge,
		HighPriority: true, ImageURL: "https://example.com/a.png",
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.MessageID != "apns-1" || res.Provider != "apns" {
		t.Fatalf("result = %+v", res)
	}
	aps := pushed["aps"].(map[string]any)
	alert := aps["alert"].(map[string]any)
	if alert["title"] != "标题" || alert["body"] != "内容" {
		t.Fatalf("aps = %v", aps)
	}
	if aps["sound"] != "default" || aps["badge"].(float64) != 2 || aps["mutable-content"].(float64) != 1 {
		t.Fatalf("aps = %v", aps)
	}
	if pushed["order_id"] != "o-1" || pushed["image"] != "https://example.com/a.png" {
		t.Fatalf("payload = %v", pushed)
	}

	// 固定时钟下第二次发送复用同一 provider token。
	if _, err := sender.Send(context.Background(), Message{Token: "device-token", Body: "b", HighPriority: true}); err != nil {
		t.Fatal(err)
	}
	if authHeader == "" {
		t.Fatal("no auth header")
	}
}

func TestAPNsBackgroundAndTokenRefresh(t *testing.T) {
	keyPEM, pub := apnsTestKey(t)
	var calls atomic.Int32
	var clockMs atomic.Int64
	base := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	clockMs.Store(base)
	srv := newAPNsTestServer(t, pub, func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		verifyAPNsJWT(t, r.Header.Get("Authorization"), pub, "TEAM", "KEY")
		if r.Header.Get("apns-push-type") != "background" || r.Header.Get("apns-priority") != "5" {
			t.Errorf("headers = %q %q", r.Header.Get("apns-push-type"), r.Header.Get("apns-priority"))
		}
		if n == 1 {
			// 模拟 token 过期，同时把时钟推进 1 秒让新 token 不同。
			clockMs.Add(1000)
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"reason":"ExpiredProviderToken"}`))
			return
		}
		body, _ := io.ReadAll(r.Body)
		var payload map[string]any
		_ = json.Unmarshal(body, &payload)
		if payload["aps"].(map[string]any)["content-available"].(float64) != 1 {
			t.Errorf("payload = %v", payload)
		}
		w.WriteHeader(http.StatusOK)
	})
	sender, err := NewAPNs(APNsConfig{
		KeyID: "KEY", TeamID: "TEAM", Topic: "com.example",
		PrivateKeyPEM: keyPEM, Endpoint: srv.URL, HTTPClient: srv.Client(),
		Now: func() time.Time { return time.UnixMilli(clockMs.Load()) },
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sender.Send(context.Background(), Message{Token: "t", Data: map[string]string{"k": "v"}}); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Fatalf("calls = %d", calls.Load())
	}
}

func TestAPNsErrors(t *testing.T) {
	keyPEM, pub := apnsTestKey(t)
	srv := newAPNsTestServer(t, pub, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusGone)
		_, _ = w.Write([]byte(`{"reason":"BadDeviceToken"}`))
	})
	sender, err := NewAPNs(APNsConfig{
		KeyID: "KEY", TeamID: "TEAM", Topic: "com.example",
		PrivateKeyPEM: keyPEM, Endpoint: srv.URL, HTTPClient: srv.Client(), MaxRetries: 3,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = sender.Send(context.Background(), Message{Token: "bad", Body: "b"})
	var pe *ProviderError
	if !errors.As(err, &pe) || pe.Status != http.StatusGone || pe.Code != "BadDeviceToken" {
		t.Fatalf("error = %#v", err)
	}
}

func TestAPNsValidation(t *testing.T) {
	keyPEM, _ := apnsTestKey(t)
	base := APNsConfig{KeyID: "K", TeamID: "T", Topic: "com.example", PrivateKeyPEM: keyPEM}
	if _, err := NewAPNs(base); err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*APNsConfig){
		func(c *APNsConfig) { c.KeyID = "" },
		func(c *APNsConfig) { c.TeamID = "" },
		func(c *APNsConfig) { c.Topic = "" },
		func(c *APNsConfig) { c.PrivateKeyPEM = "" },
		func(c *APNsConfig) { c.PrivateKeyPEM = "bad" },
		func(c *APNsConfig) { c.Endpoint = "http://example.com" },
		func(c *APNsConfig) { c.MaxRetries = -1 },
	} {
		cfg := base
		mutate(&cfg)
		if _, err := NewAPNs(cfg); err == nil {
			t.Fatalf("config %+v should fail", cfg)
		}
	}
	sender, _ := NewAPNs(base)
	if _, err := sender.Send(context.Background(), Message{Topic: "x", Body: "b"}); !errors.Is(err, ErrInvalidMessage) {
		t.Fatalf("topic target = %v", err)
	}
	if _, err := sender.Send(context.Background(), Message{Body: "b"}); !errors.Is(err, ErrInvalidMessage) {
		t.Fatalf("missing token = %v", err)
	}
	if _, err := sender.Send(context.Background(), Message{Token: "t", Data: map[string]string{"aps": "x"}}); !errors.Is(err, ErrInvalidMessage) {
		t.Fatalf("reserved data key = %v", err)
	}
	badge := -1
	if _, err := sender.Send(context.Background(), Message{Token: "t", Body: "b", Badge: &badge}); !errors.Is(err, ErrInvalidMessage) {
		t.Fatalf("badge = %v", err)
	}
	if _, err := sender.Send(context.Background(), Message{Token: "t", Body: "b", Data: map[string]string{"k": strings.Repeat("x", 5000)}}); !errors.Is(err, ErrMessageTooLarge) {
		t.Fatalf("large = %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := sender.Send(ctx, Message{Token: "t", Body: "b"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel = %v", err)
	}
}
