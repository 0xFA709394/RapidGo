package wechatpay

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const testMchID = "1900000109"
const testAppID = "wxd678efh567hg6787"
const testSerial = "SERIAL123"

func newRSAKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func privateKeyPEM(t *testing.T, key *rsa.PrivateKey) string {
	t.Helper()
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

func platformCertPEM(t *testing.T, key *rsa.PrivateKey) string {
	t.Helper()
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "WeChat Pay Platform"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

func parseAuthorization(header string) (map[string]string, bool) {
	const prefix = "WECHATPAY2-SHA256-RSA2048 "
	if !strings.HasPrefix(header, prefix) {
		return nil, false
	}
	out := map[string]string{}
	for _, part := range strings.Split(strings.TrimPrefix(header, prefix), ",") {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) != 2 {
			return nil, false
		}
		out[kv[0]] = strings.Trim(kv[1], `"`)
	}
	return out, true
}

type fakeWeChat struct {
	t           *testing.T
	merchantPub *rsa.PublicKey
	platformKey *rsa.PrivateKey
	now         func() time.Time
	nonce       atomic.Int32
	requests    atomic.Int32
}

func newFakeWeChat(t *testing.T, merchantPub *rsa.PublicKey, platformKey *rsa.PrivateKey, now func() time.Time) (*fakeWeChat, *httptest.Server) {
	f := &fakeWeChat{t: t, merchantPub: merchantPub, platformKey: platformKey, now: now}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(f.handle))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return f, srv
}

func (f *fakeWeChat) signResponse(body []byte) (string, string, string) {
	ts := strconv.FormatInt(f.now().Unix(), 10)
	nonce := "resp-nonce"
	signature, err := signRSA(f.platformKey, ts+"\n"+nonce+"\n"+string(body)+"\n")
	if err != nil {
		f.t.Errorf("sign response: %v", err)
	}
	return ts, nonce, signature
}

func (f *fakeWeChat) write(w http.ResponseWriter, status int, body string) {
	ts, nonce, sig := f.signResponse([]byte(body))
	w.Header().Set("Wechatpay-Timestamp", ts)
	w.Header().Set("Wechatpay-Nonce", nonce)
	w.Header().Set("Wechatpay-Signature", sig)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body))
}

func (f *fakeWeChat) handle(w http.ResponseWriter, r *http.Request) {
	f.requests.Add(1)
	body, _ := io.ReadAll(r.Body)
	auth, ok := parseAuthorization(r.Header.Get("Authorization"))
	if !ok {
		f.t.Errorf("bad authorization: %q", r.Header.Get("Authorization"))
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if auth["mchid"] != testMchID || auth["serial_no"] != testSerial {
		f.t.Errorf("auth fields = %v", auth)
	}
	message := r.Method + "\n" + r.URL.RequestURI() + "\n" + auth["timestamp"] + "\n" + auth["nonce_str"] + "\n" + string(body) + "\n"
	if err := verifyRSA(f.merchantPub, message, auth["signature"]); err != nil {
		f.t.Errorf("request signature: %v", err)
		w.WriteHeader(http.StatusUnauthorized)
		return
	}

	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/v3/pay/transactions/jsapi":
		var payload map[string]any
		_ = json.Unmarshal(body, &payload)
		if payload["appid"] != testAppID || payload["mchid"] != testMchID || payload["out_trade_no"] != "order-1" {
			f.t.Errorf("jsapi body = %v", payload)
		}
		f.write(w, http.StatusOK, `{"prepay_id":"prepay-1"}`)
	case r.Method == http.MethodPost && r.URL.Path == "/v3/pay/transactions/native":
		f.write(w, http.StatusOK, `{"code_url":"weixin://wxpay/bizpayurl?pr=abc"}`)
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v3/pay/transactions/out-trade-no/"):
		if strings.Contains(r.URL.Path, "bad") {
			f.write(w, http.StatusBadRequest, `{"code":"PARAM_ERROR","message":"bad order"}`)
			return
		}
		f.write(w, http.StatusOK, `{"appid":"`+testAppID+`","mchid":"`+testMchID+`","out_trade_no":"order-1","transaction_id":"tx-1","trade_state":"SUCCESS","amount":{"total":100,"currency":"CNY","payer_total":100},"payer":{"openid":"openid-1"}}`)
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/close"):
		f.write(w, http.StatusNoContent, "")
	case r.Method == http.MethodPost && r.URL.Path == "/v3/refund/domestic/refunds":
		var payload map[string]any
		_ = json.Unmarshal(body, &payload)
		if payload["out_trade_no"] != "order-1" || payload["out_refund_no"] != "refund-1" {
			f.t.Errorf("refund body = %v", payload)
		}
		f.write(w, http.StatusOK, `{"refund_id":"rf-1","out_refund_no":"refund-1","transaction_id":"tx-1","out_trade_no":"order-1","status":"PROCESSING","amount":{"total":100,"refund":40,"currency":"CNY"}}`)
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v3/refund/domestic/refunds/"):
		f.write(w, http.StatusOK, `{"refund_id":"rf-1","out_refund_no":"refund-1","transaction_id":"tx-1","out_trade_no":"order-1","status":"SUCCESS","amount":{"total":100,"refund":40,"payer_total":100,"payer_refund":40,"settlement_total":100,"settlement_refund":40,"currency":"CNY"}}`)
	case strings.Contains(r.URL.Path, "bad"):
		f.write(w, http.StatusBadRequest, `{"code":"PARAM_ERROR","message":"bad order"}`)
	default:
		f.write(w, http.StatusNotFound, `{"code":"NOT_FOUND","message":"not found"}`)
	}
}

func newTestClient(t *testing.T, srv *httptest.Server, merchantKey *rsa.PrivateKey, platformKey *rsa.PrivateKey, now func() time.Time) *Client {
	t.Helper()
	var counter atomic.Int32
	client, err := New(Config{
		MchID: testMchID, AppID: testAppID, SerialNo: testSerial,
		PrivateKeyPEM:   privateKeyPEM(t, merchantKey),
		APIv3Key:        strings.Repeat("k", 32),
		PlatformCertPEM: platformCertPEM(t, platformKey),
		Endpoint:        srv.URL,
		HTTPClient:      srv.Client(),
		Now:             now,
		Nonce:           func() string { return "nonce-" + strconv.Itoa(int(counter.Add(1))) },
	})
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func TestCreateOrderAndJSAPIParams(t *testing.T) {
	merchantKey := newRSAKey(t)
	platformKey := newRSAKey(t)
	now := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	_, srv := newFakeWeChat(t, &merchantKey.PublicKey, platformKey, func() time.Time { return now })
	client := newTestClient(t, srv, merchantKey, platformKey, func() time.Time { return now })

	order := JSAPIOrder{
		Description: "测试订单", OutTradeNo: "order-1", NotifyURL: "https://example.com/notify",
		Amount: Amount{Total: 100, Currency: "CNY"},
	}
	order.Payer.OpenID = "openid-1"
	result, err := client.CreateJSAPI(context.Background(), order)
	if err != nil {
		t.Fatal(err)
	}
	if result.PrepayID != "prepay-1" {
		t.Fatalf("prepay = %q", result.PrepayID)
	}
	params, err := client.JSAPIParams(result.PrepayID)
	if err != nil {
		t.Fatal(err)
	}
	if params.AppID != testAppID || params.Package != "prepay_id=prepay-1" || params.SignType != "RSA" {
		t.Fatalf("params = %+v", params)
	}
	message := params.AppID + "\n" + params.TimeStamp + "\n" + params.NonceStr + "\n" + params.Package + "\n"
	if err := verifyRSA(&merchantKey.PublicKey, message, params.PaySign); err != nil {
		t.Fatalf("pay sign: %v", err)
	}

	native, err := client.CreateNative(context.Background(), NativeOrder{
		Description: "测试订单", OutTradeNo: "order-2", NotifyURL: "https://example.com/notify",
		Amount: Amount{Total: 50},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(native.CodeURL, "weixin://") {
		t.Fatalf("code url = %q", native.CodeURL)
	}

	tx, err := client.QueryOrder(context.Background(), "order-1")
	if err != nil {
		t.Fatal(err)
	}
	if tx.TradeState != "SUCCESS" || tx.TransactionID != "tx-1" || tx.Amount.Total != 100 {
		t.Fatalf("tx = %+v", tx)
	}
	if err := client.CloseOrder(context.Background(), "order-1"); err != nil {
		t.Fatal(err)
	}
}

func TestAPIError(t *testing.T) {
	merchantKey := newRSAKey(t)
	platformKey := newRSAKey(t)
	now := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	_, srv := newFakeWeChat(t, &merchantKey.PublicKey, platformKey, func() time.Time { return now })
	client := newTestClient(t, srv, merchantKey, platformKey, func() time.Time { return now })
	_, err := client.QueryOrder(context.Background(), "bad-order")
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Code != "PARAM_ERROR" || apiErr.Status != http.StatusBadRequest {
		t.Fatalf("error = %#v", err)
	}
}

func TestNotificationVerifyAndDecrypt(t *testing.T) {
	merchantKey := newRSAKey(t)
	platformKey := newRSAKey(t)
	now := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	_, srv := newFakeWeChat(t, &merchantKey.PublicKey, platformKey, func() time.Time { return now })
	client := newTestClient(t, srv, merchantKey, platformKey, func() time.Time { return now })

	plaintext := []byte(`{"out_trade_no":"order-1","trade_state":"SUCCESS","transaction_id":"tx-1"}`)
	apiKey := strings.Repeat("k", 32)
	block, _ := aes.NewCipher([]byte(apiKey))
	gcm, _ := cipher.NewGCM(block)
	nonce := "abcdefghijkl"
	sealed := gcm.Seal(nil, []byte(nonce), plaintext, []byte("transaction"))
	body, _ := json.Marshal(map[string]any{
		"id": "notify-1", "event_type": "TRANSACTION.SUCCESS", "resource_type": "encrypt-resource",
		"resource": map[string]string{
			"algorithm": "AEAD_AES_256_GCM", "ciphertext": base64.StdEncoding.EncodeToString(sealed),
			"nonce": nonce, "associated_data": "transaction", "original_type": "transaction",
		},
	})
	timestamp := strconv.FormatInt(now.Unix(), 10)
	notifyNonce := "notify-nonce"
	sig, err := signRSA(platformKey, timestamp+"\n"+notifyNonce+"\n"+string(body)+"\n")
	if err != nil {
		t.Fatal(err)
	}
	header := http.Header{}
	header.Set("Wechatpay-Timestamp", timestamp)
	header.Set("Wechatpay-Nonce", notifyNonce)
	header.Set("Wechatpay-Signature", sig)
	notification, err := client.VerifyNotification(header, body)
	if err != nil {
		t.Fatal(err)
	}
	if notification.EventType != "TRANSACTION.SUCCESS" || !bytes.Equal(notification.Plaintext, plaintext) {
		t.Fatalf("notification = %+v", notification)
	}

	// 错误签名。
	header.Set("Wechatpay-Signature", "bad")
	if _, err := client.VerifyNotification(header, body); !errors.Is(err, ErrSignature) {
		t.Fatalf("bad signature = %v", err)
	}
	// 过期时间戳。
	header.Set("Wechatpay-Timestamp", strconv.FormatInt(now.Add(-time.Hour).Unix(), 10))
	header.Set("Wechatpay-Signature", sig)
	if _, err := client.VerifyNotification(header, body); !errors.Is(err, ErrExpired) {
		t.Fatalf("expired = %v", err)
	}
}

func TestNotificationBadCiphertext(t *testing.T) {
	merchantKey := newRSAKey(t)
	platformKey := newRSAKey(t)
	now := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	_, srv := newFakeWeChat(t, &merchantKey.PublicKey, platformKey, func() time.Time { return now })
	client := newTestClient(t, srv, merchantKey, platformKey, func() time.Time { return now })
	body, _ := json.Marshal(map[string]any{
		"id": "n", "event_type": "TRANSACTION.SUCCESS",
		"resource": map[string]string{
			"ciphertext":      base64.StdEncoding.EncodeToString([]byte("bad")),
			"nonce":           "abcdefghijkl",
			"associated_data": "transaction",
		},
	})
	timestamp := strconv.FormatInt(now.Unix(), 10)
	sig, _ := signRSA(platformKey, timestamp+"\nnonce\n"+string(body)+"\n")
	header := http.Header{}
	header.Set("Wechatpay-Timestamp", timestamp)
	header.Set("Wechatpay-Nonce", "nonce")
	header.Set("Wechatpay-Signature", sig)
	if _, err := client.VerifyNotification(header, body); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("bad ciphertext = %v", err)
	}
}

func TestConfigValidation(t *testing.T) {
	merchantKey := newRSAKey(t)
	platformKey := newRSAKey(t)
	base := Config{
		MchID: testMchID, AppID: testAppID, SerialNo: testSerial,
		PrivateKeyPEM:   privateKeyPEM(t, merchantKey),
		APIv3Key:        strings.Repeat("k", 32),
		PlatformCertPEM: platformCertPEM(t, platformKey),
	}
	if _, err := New(base); err != nil {
		t.Fatal(err)
	}
	cases := []func(*Config){
		func(c *Config) { c.MchID = "" },
		func(c *Config) { c.AppID = "" },
		func(c *Config) { c.SerialNo = "" },
		func(c *Config) { c.PrivateKeyPEM = "" },
		func(c *Config) { c.APIv3Key = "short" },
		func(c *Config) { c.Endpoint = "http://example.com" },
		func(c *Config) { c.PlatformCertPEM = "bad" },
	}
	for _, mutate := range cases {
		cfg := base
		mutate(&cfg)
		if _, err := New(cfg); err == nil {
			t.Fatalf("config %+v should fail", cfg)
		}
	}
}

func TestNotificationRequiresPlatformCert(t *testing.T) {
	merchantKey := newRSAKey(t)
	client, err := New(Config{
		MchID: testMchID, AppID: testAppID, SerialNo: testSerial,
		PrivateKeyPEM: privateKeyPEM(t, merchantKey),
		APIv3Key:      strings.Repeat("k", 32),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.VerifyNotification(http.Header{}, nil); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("missing platform cert = %v", err)
	}
}
