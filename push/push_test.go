package push

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const testEmail = "svc@example.iam.gserviceaccount.com"

func serviceAccountJSON(t *testing.T, tokenURL, project string) ([]byte, *rsa.PublicKey) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	pemKey := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	data, err := json.Marshal(map[string]string{
		"project_id":   project,
		"client_email": testEmail,
		"private_key":  string(pemKey),
		"token_uri":    tokenURL,
	})
	if err != nil {
		t.Fatal(err)
	}
	return data, &key.PublicKey
}

func TestMemorySender(t *testing.T) {
	s := NewMemorySender()
	if _, err := s.Send(context.Background(), Message{}); !errors.Is(err, ErrInvalidMessage) {
		t.Fatalf("empty message = %v", err)
	}
	if _, err := s.Send(context.Background(), Message{Token: "t", Topic: "x", Body: "b"}); !errors.Is(err, ErrInvalidMessage) {
		t.Fatalf("both targets = %v", err)
	}
	res, err := s.Send(context.Background(), Message{Token: "t", Body: "hello", Data: map[string]string{"k": "v"}})
	if err != nil || res.Provider != "memory" || res.MessageID == "" {
		t.Fatalf("send = %+v, %v", res, err)
	}
	last, ok := s.Last()
	if !ok || last.Data["k"] != "v" {
		t.Fatalf("last = %+v", last)
	}
	msgs := s.Messages()
	msgs[0].Data["k"] = "changed"
	if again, _ := s.Last(); again.Data["k"] != "v" {
		t.Fatal("Messages must deep copy")
	}
	s.Fail(errors.New("down"))
	if _, err := s.Send(context.Background(), Message{Token: "t", Body: "b"}); err == nil {
		t.Fatal("expected injected error")
	}
}

func TestMessageValidation(t *testing.T) {
	s := NewMemorySender()
	cases := []Message{
		{},
		{Token: "t", Topic: "x", Body: "b"},
		{Token: "t"},
		{Token: "t", Data: map[string]string{"": "v"}},
		{Token: "t", Body: "b", Badge: intPtr(-1)},
		{Token: strings.Repeat("t", 4097), Body: "b"},
	}
	for _, msg := range cases {
		if _, err := s.Send(context.Background(), msg); !errors.Is(err, ErrInvalidMessage) {
			t.Fatalf("message %+v error = %v", msg, err)
		}
	}
	badge := 3
	if _, err := s.Send(context.Background(), Message{Token: "t", Body: "b", Badge: &badge}); err != nil {
		t.Fatal(err)
	}
}

func intPtr(v int) *int { return &v }

func TestFCMTokenAndSend(t *testing.T) {
	var (
		authCalls  atomic.Int32
		fcmCalls   atomic.Int32
		fcmAuth    string
		fcmPayload map[string]any
	)
	var publicKey *rsa.PublicKey
	var tokenURL string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/token":
			authCalls.Add(1)
			_ = r.ParseForm()
			assertion := r.PostFormValue("assertion")
			parts := strings.Split(assertion, ".")
			if len(parts) != 3 {
				t.Errorf("assertion parts = %d", len(parts))
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			headerJSON, _ := base64.RawURLEncoding.DecodeString(parts[0])
			claimsJSON, _ := base64.RawURLEncoding.DecodeString(parts[1])
			var header, claims map[string]any
			_ = json.Unmarshal(headerJSON, &header)
			_ = json.Unmarshal(claimsJSON, &claims)
			if header["alg"] != "RS256" || claims["iss"] != testEmail || claims["aud"] != tokenURL ||
				claims["scope"] != fcmScope {
				t.Errorf("jwt header/claims = %v / %v", header, claims)
			}
			digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
			sig, _ := base64.RawURLEncoding.DecodeString(parts[2])
			if err := rsa.VerifyPKCS1v15(publicKey, crypto.SHA256, digest[:], sig); err != nil {
				t.Errorf("jwt signature: %v", err)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"access_token":"at-1","expires_in":3600,"token_type":"Bearer"}`))
		case strings.HasPrefix(r.URL.Path, "/v1/projects/proj/messages:send"):
			fcmCalls.Add(1)
			fcmAuth = r.Header.Get("Authorization")
			body, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(body, &fcmPayload)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"name":"projects/proj/messages/1"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	tokenURL = server.URL + "/token"
	data, pub := serviceAccountJSON(t, tokenURL, "proj")
	publicKey = pub
	now := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	sender, err := NewFCM(FCMConfig{
		CredentialsJSON: data,
		Endpoint:        server.URL,
		Now:             func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	badge := 3
	res, err := sender.Send(context.Background(), Message{
		Token:        "device-token",
		Title:        "标题",
		Body:         "内容",
		ImageURL:     "https://example.com/a.png",
		Data:         map[string]string{"order_id": "o-1"},
		Sound:        "default",
		Badge:        &badge,
		HighPriority: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.MessageID != "projects/proj/messages/1" || res.Provider != "fcm" {
		t.Fatalf("result = %+v", res)
	}
	if fcmAuth != "Bearer at-1" || fcmCalls.Load() != 1 || authCalls.Load() != 1 {
		t.Fatalf("auth=%q fcm=%d token=%d", fcmAuth, fcmCalls.Load(), authCalls.Load())
	}
	msg := fcmPayload["message"].(map[string]any)
	if msg["token"] != "device-token" {
		t.Fatalf("payload = %v", fcmPayload)
	}
	notification := msg["notification"].(map[string]any)
	if notification["title"] != "标题" || notification["body"] != "内容" || notification["image"] != "https://example.com/a.png" {
		t.Fatalf("notification = %v", notification)
	}
	if data := msg["data"].(map[string]any); data["order_id"] != "o-1" {
		t.Fatalf("data = %v", data)
	}
	android := msg["android"].(map[string]any)
	if android["priority"] != "high" {
		t.Fatalf("android = %v", android)
	}
	apns := msg["apns"].(map[string]any)
	payload := apns["payload"].(map[string]any)
	aps := payload["aps"].(map[string]any)
	if aps["sound"] != "default" || aps["badge"].(float64) != 3 {
		t.Fatalf("aps = %v", aps)
	}

	// 第二次发送复用缓存 token。
	if _, err := sender.Send(context.Background(), Message{Topic: "news", Body: "b"}); err != nil {
		t.Fatal(err)
	}
	if authCalls.Load() != 1 {
		t.Fatalf("token should be cached, calls = %d", authCalls.Load())
	}

	// 时间前进超过 token 有效期后重新获取。
	now = now.Add(2 * time.Hour)
	if _, err := sender.Send(context.Background(), Message{Token: "t", Body: "b"}); err != nil {
		t.Fatal(err)
	}
	if authCalls.Load() != 2 {
		t.Fatalf("token should refresh, calls = %d", authCalls.Load())
	}
}

func TestFCM401Refresh(t *testing.T) {
	var authCalls, fcmCalls atomic.Int32
	var lastAuth string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			n := authCalls.Add(1)
			_, _ = w.Write([]byte(fmt.Sprintf(`{"access_token":"at-%d","expires_in":3600}`, n)))
			return
		}
		n := fcmCalls.Add(1)
		lastAuth = r.Header.Get("Authorization")
		if n == 1 {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"code":401,"message":"expired","status":"UNAUTHENTICATED"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"name":"ok"}`))
	}))
	defer server.Close()
	data, _ := serviceAccountJSON(t, server.URL+"/token", "proj")
	sender, err := NewFCM(FCMConfig{CredentialsJSON: data, Endpoint: server.URL, Now: time.Now})
	if err != nil {
		t.Fatal(err)
	}
	res, err := sender.Send(context.Background(), Message{Token: "t", Body: "b"})
	if err != nil {
		t.Fatal(err)
	}
	if res.MessageID != "ok" || authCalls.Load() != 2 || fcmCalls.Load() != 2 || lastAuth != "Bearer at-2" {
		t.Fatalf("res=%+v auth=%d fcm=%d last=%q", res, authCalls.Load(), fcmCalls.Load(), lastAuth)
	}
}

func TestFCMRetryAndErrors(t *testing.T) {
	var fcmCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			_, _ = w.Write([]byte(`{"access_token":"at","expires_in":3600}`))
			return
		}
		n := fcmCalls.Add(1)
		if n < 3 {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`{"error":{"code":502,"message":"retry","status":"UNAVAILABLE"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"name":"ok"}`))
	}))
	defer server.Close()
	data, _ := serviceAccountJSON(t, server.URL+"/token", "proj")
	sender, err := NewFCM(FCMConfig{
		CredentialsJSON: data, Endpoint: server.URL, MaxRetries: 2, RetryBackoff: time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sender.Send(context.Background(), Message{Token: "t", Body: "b"}); err != nil {
		t.Fatal(err)
	}
	if fcmCalls.Load() != 3 {
		t.Fatalf("attempts = %d", fcmCalls.Load())
	}

	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			_, _ = w.Write([]byte(`{"access_token":"at","expires_in":3600}`))
			return
		}
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"code":400,"message":"invalid token","status":"INVALID_ARGUMENT"}}`))
	}))
	defer bad.Close()
	data, _ = serviceAccountJSON(t, bad.URL+"/token", "proj")
	sender, _ = NewFCM(FCMConfig{CredentialsJSON: data, Endpoint: bad.URL, MaxRetries: 3, RetryBackoff: time.Millisecond})
	_, err = sender.Send(context.Background(), Message{Token: "t", Body: "b"})
	var pe *ProviderError
	if !errors.As(err, &pe) || pe.Status != http.StatusBadRequest || pe.Code != "INVALID_ARGUMENT" {
		t.Fatalf("error = %#v", err)
	}
}

func TestFCMConfigValidation(t *testing.T) {
	data, _ := serviceAccountJSON(t, "https://example.com/token", "proj")
	cases := []FCMConfig{
		{},
		{CredentialsJSON: data, CredentialsFile: "x.json"},
		{CredentialsJSON: []byte("not json")},
		{CredentialsJSON: []byte(`{"client_email":"a","private_key":"bad"}`)},
		{CredentialsJSON: data, Endpoint: "ftp://x"},
		{CredentialsJSON: data, TokenURL: "bad"},
		{CredentialsJSON: data, MaxRetries: -1},
	}
	for _, cfg := range cases {
		if _, err := NewFCM(cfg); err == nil {
			t.Fatalf("config %+v should fail", cfg)
		}
	}
	if _, err := NewFCM(FCMConfig{CredentialsJSON: data}); err != nil {
		t.Fatal(err)
	}
}

func TestFCMMessageTooLarge(t *testing.T) {
	data, _ := serviceAccountJSON(t, "https://example.com/token", "proj")
	sender, err := NewFCM(FCMConfig{CredentialsJSON: data})
	if err != nil {
		t.Fatal(err)
	}
	_, err = sender.Send(context.Background(), Message{Token: "t", Body: "b", Data: map[string]string{"k": strings.Repeat("x", 5000)}})
	if !errors.Is(err, ErrMessageTooLarge) {
		t.Fatalf("large = %v", err)
	}
}

func TestFCMContextCancel(t *testing.T) {
	data, _ := serviceAccountJSON(t, "https://example.com/token", "proj")
	sender, _ := NewFCM(FCMConfig{CredentialsJSON: data})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := sender.Send(ctx, Message{Token: "t", Body: "b"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel = %v", err)
	}
}
