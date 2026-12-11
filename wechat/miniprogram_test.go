package wechat

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type wechatFake struct {
	mu           sync.Mutex
	tokenCalls   atomic.Int32
	subscribe    map[string]any
	phoneCode    string
	subscribeErr int
	phone        map[string]any
}

func (f *wechatFake) server(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch r.URL.Path {
		case "/sns/jscode2session":
			if r.URL.Query().Get("js_code") == "bad" {
				_, _ = w.Write([]byte(`{"errcode":40029,"errmsg":"invalid code"}`))
				return
			}
			if r.URL.Query().Get("appid") != "app-id" || r.URL.Query().Get("secret") != "secret" {
				t.Errorf("code2session query = %v", r.URL.Query())
			}
			_, _ = w.Write([]byte(`{"openid":"openid-1","unionid":"unionid-1","session_key":"` + strings.Repeat("a", 24) + `"}`))
		case "/cgi-bin/token":
			f.tokenCalls.Add(1)
			_, _ = w.Write([]byte(`{"access_token":"token-1","expires_in":7200}`))
		case "/cgi-bin/message/subscribe/send":
			if r.URL.Query().Get("access_token") == "" {
				t.Error("missing access token")
			}
			body, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(body, &f.subscribe)
			if f.subscribeErr != 0 {
				_, _ = w.Write([]byte(`{"errcode":40001,"errmsg":"invalid token"}`))
				f.subscribeErr = 0
				return
			}
			_, _ = w.Write([]byte(`{"errcode":0,"errmsg":"ok"}`))
		case "/wxa/business/getuserphonenumber":
			body, _ := io.ReadAll(r.Body)
			var payload map[string]string
			_ = json.Unmarshal(body, &payload)
			f.phoneCode = payload["code"]
			_ = json.NewEncoder(w).Encode(f.phone)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func newWechatClient(t *testing.T, srv *httptest.Server, now func() time.Time) *Client {
	t.Helper()
	client, err := New(Config{AppID: "app-id", AppSecret: "secret", Endpoint: srv.URL, HTTPClient: srv.Client(), Now: now})
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func TestCode2Session(t *testing.T) {
	fake := &wechatFake{}
	srv := fake.server(t)
	client := newWechatClient(t, srv, time.Now)
	session, err := client.Code2Session(context.Background(), "code-1")
	if err != nil {
		t.Fatal(err)
	}
	if session.OpenID != "openid-1" || session.UnionID != "unionid-1" || session.SessionKey == "" {
		t.Fatalf("session = %+v", session)
	}
	if _, err := client.Code2Session(context.Background(), "bad"); err == nil {
		t.Fatal("bad code should fail")
	} else {
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.Code != 40029 {
			t.Fatalf("error = %v", err)
		}
	}
	if _, err := client.Code2Session(context.Background(), ""); err == nil {
		t.Fatal("empty code should fail")
	}
}

func TestAccessTokenCache(t *testing.T) {
	fake := &wechatFake{}
	srv := fake.server(t)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	client := newWechatClient(t, srv, func() time.Time { return now })
	token, err := client.AccessToken(context.Background())
	if err != nil || token != "token-1" {
		t.Fatalf("token = %q, %v", token, err)
	}
	if _, err := client.AccessToken(context.Background()); err != nil {
		t.Fatal(err)
	}
	if fake.tokenCalls.Load() != 1 {
		t.Fatalf("token calls = %d", fake.tokenCalls.Load())
	}
	now = now.Add(3 * time.Hour)
	if _, err := client.AccessToken(context.Background()); err != nil {
		t.Fatal(err)
	}
	if fake.tokenCalls.Load() != 2 {
		t.Fatalf("token calls after expiry = %d", fake.tokenCalls.Load())
	}
}

func TestSubscribeMessageAndTokenRetry(t *testing.T) {
	fake := &wechatFake{subscribeErr: 1}
	srv := fake.server(t)
	client := newWechatClient(t, srv, time.Now)
	err := client.SendSubscribeMessage(context.Background(), SubscribeMessage{
		ToUser: "openid-1", TemplateID: "tpl-1", Page: "pages/order/index",
		Data: map[string]SubscribeValue{"thing1": {Value: "订单"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if fake.subscribe["touser"] != "openid-1" || fake.subscribe["template_id"] != "tpl-1" {
		t.Fatalf("subscribe = %v", fake.subscribe)
	}
	if fake.tokenCalls.Load() < 2 {
		t.Fatalf("token retry calls = %d", fake.tokenCalls.Load())
	}
	if err := client.SendSubscribeMessage(context.Background(), SubscribeMessage{}); err == nil {
		t.Fatal("empty message should fail")
	}
}

func TestPhoneNumber(t *testing.T) {
	fake := &wechatFake{phone: map[string]any{
		"phoneNumber": "13800138000", "purePhoneNumber": "13800138000", "countryCode": "86",
		"watermark": map[string]any{"appid": "app-id", "timestamp": 1},
	}}
	srv := fake.server(t)
	client := newWechatClient(t, srv, time.Now)
	phone, err := client.GetPhoneNumber(context.Background(), "phone-code")
	if err != nil {
		t.Fatal(err)
	}
	if phone.PhoneNumber != "13800138000" || fake.phoneCode != "phone-code" {
		t.Fatalf("phone = %+v code=%q", phone, fake.phoneCode)
	}
	if _, err := client.GetPhoneNumber(context.Background(), ""); err == nil {
		t.Fatal("empty code should fail")
	}
}

func encryptUserData(t *testing.T, key, iv, plaintext []byte) string {
	t.Helper()
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	padding := aes.BlockSize - len(plaintext)%aes.BlockSize
	data := append(append([]byte{}, plaintext...), bytes.Repeat([]byte{byte(padding)}, padding)...)
	out := make([]byte, len(data))
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(out, data)
	return base64.StdEncoding.EncodeToString(out)
}

func TestDecryptUserData(t *testing.T) {
	srv := (&wechatFake{}).server(t)
	client := newWechatClient(t, srv, time.Now)
	key := []byte(strings.Repeat("k", 16))
	iv := []byte(strings.Repeat("i", 16))
	plaintext := []byte(`{"nickName":"Alice","watermark":{"appid":"app-id","timestamp":1}}`)
	encrypted := encryptUserData(t, key, iv, plaintext)
	decoded, err := client.DecryptUserData(base64.StdEncoding.EncodeToString(key), encrypted, base64.StdEncoding.EncodeToString(iv))
	if err != nil || !bytes.Equal(decoded, plaintext) {
		t.Fatalf("decrypt = %s, %v", decoded, err)
	}
	wrong := []byte(`{"nickName":"Alice","watermark":{"appid":"other","timestamp":1}}`)
	if _, err := client.DecryptUserData(base64.StdEncoding.EncodeToString(key), encryptUserData(t, key, iv, wrong), base64.StdEncoding.EncodeToString(iv)); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("wrong appid = %v", err)
	}
	if _, err := client.DecryptUserData("bad", encrypted, base64.StdEncoding.EncodeToString(iv)); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("bad key = %v", err)
	}
}

func TestWechatValidation(t *testing.T) {
	if _, err := New(Config{}); err == nil {
		t.Fatal("missing config should fail")
	}
	if _, err := New(Config{AppID: "a", AppSecret: "s", Endpoint: "ftp://x"}); err == nil {
		t.Fatal("bad endpoint should fail")
	}
}
