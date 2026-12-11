package webpush

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/internal/hkdf"
	"github.com/rapidgo/rapidgo/metrics"
)

func testSubscription(t *testing.T) (Subscription, *ecdh.PrivateKey, []byte) {
	t.Helper()
	uaKey, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	auth := make([]byte, 16)
	if _, err := rand.Read(auth); err != nil {
		t.Fatal(err)
	}
	return Subscription{
		Endpoint: "https://push.example.com/sub/1",
		P256DH:   base64.RawURLEncoding.EncodeToString(uaKey.PublicKey().Bytes()),
		Auth:     base64.RawURLEncoding.EncodeToString(auth),
	}, uaKey, auth
}

func decryptBody(t *testing.T, uaKey *ecdh.PrivateKey, auth, body []byte) []byte {
	t.Helper()
	if len(body) < 21 {
		t.Fatalf("body too short: %d", len(body))
	}
	salt := body[:16]
	rs := binary.BigEndian.Uint32(body[16:20])
	if rs != 4096 {
		t.Fatalf("record size = %d", rs)
	}
	idLen := int(body[20])
	if idLen != 65 || len(body) < 21+idLen {
		t.Fatalf("idlen = %d, body = %d", idLen, len(body))
	}
	asPub := body[21 : 21+idLen]
	ciphertext := body[21+idLen:]
	asKey, err := ecdh.P256().NewPublicKey(asPub)
	if err != nil {
		t.Fatal(err)
	}
	shared, err := uaKey.ECDH(asKey)
	if err != nil {
		t.Fatal(err)
	}
	uaPub := uaKey.PublicKey().Bytes()
	prkKey := hkdf.Extract(sha256.New, shared, auth)
	info := append([]byte("WebPush: info\x00"), uaPub...)
	info = append(info, asPub...)
	ikm := make([]byte, 32)
	if _, err := io.ReadFull(hkdf.Expand(sha256.New, prkKey, info), ikm); err != nil {
		t.Fatal(err)
	}
	prk := hkdf.Extract(sha256.New, ikm, salt)
	cek := make([]byte, 16)
	if _, err := io.ReadFull(hkdf.Expand(sha256.New, prk, []byte("Content-Encoding: aes128gcm\x00")), cek); err != nil {
		t.Fatal(err)
	}
	nonce := make([]byte, 12)
	if _, err := io.ReadFull(hkdf.Expand(sha256.New, prk, []byte("Content-Encoding: nonce\x00")), nonce); err != nil {
		t.Fatal(err)
	}
	block, err := aes.NewCipher(cek)
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	plaintext, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(plaintext) == 0 || plaintext[len(plaintext)-1] != 0x02 {
		t.Fatal("missing record delimiter")
	}
	return plaintext[:len(plaintext)-1]
}

func TestWebPushSend(t *testing.T) {
	publicKey, privateKey, err := GenerateVAPIDKeys()
	if err != nil {
		t.Fatal(err)
	}
	pubBytes, _ := base64.RawURLEncoding.DecodeString(publicKey)
	vapidPub := &ecdsa.PublicKey{Curve: elliptic.P256()}
	vapidPub.X, vapidPub.Y = elliptic.Unmarshal(elliptic.P256(), pubBytes)
	if vapidPub.X == nil {
		t.Fatal("bad public key")
	}
	subscription, uaKey, auth := testSubscription(t)
	var gotBody []byte
	var gotHeaders http.Header
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHeaders = r.Header.Clone()
		authHeader := r.Header.Get("Authorization")
		if !strings.HasPrefix(authHeader, "vapid t=") {
			t.Errorf("authorization = %q", authHeader)
		}
		parts := strings.Split(strings.TrimPrefix(authHeader, "vapid t="), ", k=")
		if len(parts) != 2 {
			t.Errorf("vapid header = %q", authHeader)
		} else {
			token := parts[0]
			jwtParts := strings.Split(token, ".")
			if len(jwtParts) != 3 {
				t.Errorf("jwt parts = %d", len(jwtParts))
			} else {
				headerJSON, _ := base64.RawURLEncoding.DecodeString(jwtParts[0])
				claimsJSON, _ := base64.RawURLEncoding.DecodeString(jwtParts[1])
				var header, claims map[string]any
				_ = json.Unmarshal(headerJSON, &header)
				_ = json.Unmarshal(claimsJSON, &claims)
				if header["alg"] != "ES256" || claims["aud"] != "https://"+r.Host {
					t.Errorf("jwt = %v / %v", header, claims)
				}
				digest := sha256.Sum256([]byte(jwtParts[0] + "." + jwtParts[1]))
				sig, _ := base64.RawURLEncoding.DecodeString(jwtParts[2])
				if len(sig) != 64 {
					t.Errorf("sig len = %d", len(sig))
				} else if !ecdsa.Verify(vapidPub, digest[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
					t.Error("vapid signature invalid")
				}
			}
		}
		gotBody, _ = io.ReadAll(r.Body)
		w.Header().Set("Location", "https://push.example.com/msg/1")
		w.WriteHeader(http.StatusCreated)
	}))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()
	subscription.Endpoint = srv.URL + "/push"

	sender, err := New(Config{
		VAPIDPublicKey: publicKey, VAPIDPrivateKey: privateKey,
		Subject: "mailto:ops@example.com", TTL: time.Hour,
		Urgency: "high", Topic: "orders",
		HTTPClient: srv.Client(), MaxRetries: 0,
	})
	if err != nil {
		t.Fatal(err)
	}
	notification := Notification{
		Title: "订单已支付", Body: "订单 o-1 已支付", URL: "/orders/o-1",
		Data: map[string]any{"order_id": "o-1"},
	}
	result, err := sender.SendNotification(context.Background(), subscription, notification)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != http.StatusCreated || result.MessageID == "" || result.Provider != "webpush" {
		t.Fatalf("result = %+v", result)
	}
	if gotHeaders.Get("Content-Encoding") != "aes128gcm" || gotHeaders.Get("TTL") != "3600" ||
		gotHeaders.Get("Urgency") != "high" || gotHeaders.Get("Topic") != "orders" {
		t.Fatalf("headers = %v", gotHeaders)
	}
	plaintext := decryptBody(t, uaKey, auth, gotBody)
	var got Notification
	if err := json.Unmarshal(plaintext, &got); err != nil || got.Title != notification.Title || got.Data["order_id"] != "o-1" {
		t.Fatalf("payload = %s, %v", plaintext, err)
	}
}

func TestWebPushGoneAndRetry(t *testing.T) {
	publicKey, privateKey, _ := GenerateVAPIDKeys()
	subscription, _, _ := testSubscription(t)
	var calls atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if n == 1 {
			w.WriteHeader(http.StatusGone)
			_, _ = w.Write([]byte("gone"))
			return
		}
		w.WriteHeader(http.StatusCreated)
	}))
	srv.StartTLS()
	defer srv.Close()
	subscription.Endpoint = srv.URL + "/push"
	sender, err := New(Config{
		VAPIDPublicKey: publicKey, VAPIDPrivateKey: privateKey,
		Subject: "mailto:ops@example.com", HTTPClient: srv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = sender.Send(context.Background(), subscription, []byte(`{}`))
	if !errors.Is(err, ErrGone) {
		t.Fatalf("gone = %v", err)
	}

	// 5xx 重试。
	var retryCalls atomic.Int32
	retrySrv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if retryCalls.Add(1) == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusCreated)
	}))
	retrySrv.StartTLS()
	defer retrySrv.Close()
	subscription.Endpoint = retrySrv.URL + "/push"
	sender, _ = New(Config{
		VAPIDPublicKey: publicKey, VAPIDPrivateKey: privateKey,
		Subject: "mailto:ops@example.com", HTTPClient: retrySrv.Client(),
		MaxRetries: 1, RetryBackoff: time.Millisecond,
	})
	_, err = sender.Send(context.Background(), subscription, []byte(`{}`))
	if err != nil || retryCalls.Load() != 2 {
		t.Fatalf("retry err=%v calls=%d", err, retryCalls.Load())
	}
}

func TestWebPushValidation(t *testing.T) {
	publicKey, privateKey, _ := GenerateVAPIDKeys()
	otherPub, _, _ := GenerateVAPIDKeys()
	base := Config{VAPIDPublicKey: publicKey, VAPIDPrivateKey: privateKey, Subject: "mailto:a@b.c"}
	if _, err := New(base); err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*Config){
		func(c *Config) { c.VAPIDPrivateKey = "" },
		func(c *Config) { c.Subject = "not-a-subject" },
		func(c *Config) { c.VAPIDPublicKey = otherPub },
		func(c *Config) { c.Urgency = "urgent" },
		func(c *Config) { c.Topic = strings.Repeat("x", 33) },
		func(c *Config) { c.MaxRetries = -1 },
	} {
		cfg := base
		mutate(&cfg)
		if _, err := New(cfg); err == nil {
			t.Fatalf("config %+v should fail", cfg)
		}
	}
	sender, _ := New(base)
	subscription, _, _ := testSubscription(t)
	if _, err := sender.Send(context.Background(), Subscription{Endpoint: "http://insecure", P256DH: subscription.P256DH, Auth: subscription.Auth}, []byte("x")); !errors.Is(err, ErrInvalidSubscription) {
		t.Fatalf("http endpoint = %v", err)
	}
	if _, err := sender.Send(context.Background(), Subscription{Endpoint: subscription.Endpoint, P256DH: "bad", Auth: subscription.Auth}, []byte("x")); !errors.Is(err, ErrInvalidSubscription) {
		t.Fatalf("bad p256dh = %v", err)
	}
	if _, err := sender.Send(context.Background(), subscription, make([]byte, 5000)); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("large payload = %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := sender.Send(ctx, subscription, []byte("x")); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel = %v", err)
	}
}

func TestWebPushBlocksPrivateNetworks(t *testing.T) {
	publicKey, privateKey, err := GenerateVAPIDKeys()
	if err != nil {
		t.Fatal(err)
	}
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()
	subscription, _, _ := testSubscription(t)
	subscription.Endpoint = srv.URL + "/push"
	sender, err := New(Config{
		VAPIDPublicKey: publicKey, VAPIDPrivateKey: privateKey, Subject: "mailto:a@b.c",
		BlockPrivateNetworks: true, MaxRetries: 0,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sender.SendNotification(context.Background(), subscription, Notification{Title: "x"}); err == nil {
		t.Fatal("private push endpoint should be blocked")
	}
	if hits.Load() != 0 {
		t.Fatal("blocked push endpoint was reached")
	}
	if _, err := New(Config{
		VAPIDPublicKey: publicKey, VAPIDPrivateKey: privateKey, Subject: "mailto:a@b.c",
		BlockPrivateNetworks: true, HTTPClient: &http.Client{},
	}); err == nil {
		t.Fatal("custom client with SSRF blocking should be rejected")
	}
}

func TestWebPushAllowedHosts(t *testing.T) {
	publicKey, privateKey, err := GenerateVAPIDKeys()
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()
	subscription, _, _ := testSubscription(t)
	subscription.Endpoint = srv.URL + "/push"
	blocked, err := New(Config{
		VAPIDPublicKey: publicKey, VAPIDPrivateKey: privateKey, Subject: "mailto:a@b.c",
		AllowedHosts: []string{"example.com"}, MaxRetries: 0,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := blocked.SendNotification(context.Background(), subscription, Notification{Title: "x"}); err == nil {
		t.Fatal("non-allowlisted push endpoint should fail")
	}
}

func TestNewRejectsInvalidAllowedHost(t *testing.T) {
	if _, err := New(Config{AllowedHosts: []string{"https://example.com"}}); err == nil {
		t.Fatal("invalid allowed host should fail")
	}
}

func TestWebPushMetrics(t *testing.T) {
	publicKey, privateKey, err := GenerateVAPIDKeys()
	if err != nil {
		t.Fatal(err)
	}
	subscription, _, _ := testSubscription(t)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()
	subscription.Endpoint = srv.URL + "/push"
	registry := metrics.New("test")
	sender, err := New(Config{
		VAPIDPublicKey: publicKey, VAPIDPrivateKey: privateKey,
		Subject: "mailto:ops@example.com", HTTPClient: srv.Client(),
		Metrics: registry,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sender.SendNotification(context.Background(), subscription, Notification{Title: "hi"}); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	registry.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := rec.Body.String()
	if !strings.Contains(body, `test_webpush_deliveries_total{result="ok"} 1`) {
		t.Fatalf("webpush metrics missing:\n%s", body)
	}
}

func TestWebPushErrorReasonMetric(t *testing.T) {
	publicKey, privateKey, err := GenerateVAPIDKeys()
	if err != nil {
		t.Fatal(err)
	}
	registry := metrics.New("test")
	sender, err := New(Config{
		VAPIDPublicKey: publicKey, VAPIDPrivateKey: privateKey,
		Subject: "mailto:ops@example.com", Metrics: registry,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sender.Send(context.Background(), Subscription{Endpoint: "http://insecure.example"}, []byte("x")); !errors.Is(err, ErrInvalidSubscription) {
		t.Fatalf("error = %v", err)
	}
	rec := httptest.NewRecorder()
	registry.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if !strings.Contains(rec.Body.String(), `test_webpush_errors_total{reason="subscription"} 1`) {
		t.Fatalf("error reason metric missing:\n%s", rec.Body.String())
	}
}
