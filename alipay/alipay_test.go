package alipay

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
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"testing"
	"time"
)

const (
	testAppID = "2021000000000001"
)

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

func publicKeyPEM(t *testing.T, key *rsa.PublicKey) string {
	t.Helper()
	der, err := x509.MarshalPKIXPublicKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
}

func canonicalRequest(values map[string]string) string {
	keys := make([]string, 0, len(values))
	for key := range values {
		if key == "sign" {
			continue
		}
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		parts = append(parts, key+"="+values[key])
	}
	return strings.Join(parts, "&")
}

func canonicalNotify(values map[string]string) string {
	keys := make([]string, 0, len(values))
	for key := range values {
		if key == "sign" || key == "sign_type" {
			continue
		}
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		parts = append(parts, key+"="+values[key])
	}
	return strings.Join(parts, "&")
}

func signRSA(t *testing.T, key *rsa.PrivateKey, content string) string {
	t.Helper()
	digest := sha256.Sum256([]byte(content))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(sig)
}

func verifyRSA(t *testing.T, key *rsa.PublicKey, content, signature string) {
	t.Helper()
	decoded, err := base64.StdEncoding.DecodeString(signature)
	if err != nil {
		t.Fatalf("decode signature: %v", err)
	}
	digest := sha256.Sum256([]byte(content))
	if err := rsa.VerifyPKCS1v15(key, crypto.SHA256, digest[:], decoded); err != nil {
		t.Fatalf("verify signature: %v", err)
	}
}

func valuesToMap(values url.Values) map[string]string {
	out := make(map[string]string, len(values))
	for key := range values {
		out[key] = values.Get(key)
	}
	return out
}

type fakeAlipay struct {
	t         *testing.T
	appPub    *rsa.PublicKey
	alipayKey *rsa.PrivateKey
	now       func() time.Time
	calls     int
}

func newFakeAlipay(t *testing.T, appPub *rsa.PublicKey, alipayKey *rsa.PrivateKey, now func() time.Time) (*fakeAlipay, *httptest.Server) {
	f := &fakeAlipay{t: t, appPub: appPub, alipayKey: alipayKey, now: now}
	srv := httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(srv.Close)
	return f, srv
}

func (f *fakeAlipay) handle(w http.ResponseWriter, r *http.Request) {
	f.calls++
	if err := r.ParseForm(); err != nil {
		f.t.Errorf("parse form: %v", err)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	params := valuesToMap(r.PostForm)
	signature := params["sign"]
	verifyRSA(f.t, f.appPub, canonicalRequest(params), signature)
	if params["app_id"] != testAppID {
		f.t.Errorf("app_id = %q", params["app_id"])
	}
	method := params["method"]
	responseKey := strings.ReplaceAll(method, ".", "_") + "_response"

	var node []byte
	switch method {
	case "alipay.trade.precreate":
		node = []byte(`{"code":"10000","msg":"Success","out_trade_no":"o-1","qr_code":"https://qr.alipay.com/abc"}`)
	case "alipay.trade.query":
		var biz map[string]string
		_ = json.Unmarshal([]byte(params["biz_content"]), &biz)
		if biz["out_trade_no"] == "bad" {
			node = []byte(`{"code":"40004","msg":"Business Failed","sub_code":"ACQ.TRADE_NOT_EXIST","sub_msg":"trade not exist"}`)
		} else {
			node = []byte(`{"code":"10000","msg":"Success","out_trade_no":"o-1","trade_no":"t-1","trade_status":"TRADE_SUCCESS","total_amount":"0.01"}`)
		}
	case "alipay.trade.close":
		node = []byte(`{"code":"10000","msg":"Success","out_trade_no":"o-1"}`)
	case "alipay.trade.refund":
		node = []byte(`{"code":"10000","msg":"Success","out_trade_no":"o-1","trade_no":"t-1","fund_change":"Y","refund_fee":"0.01"}`)
	default:
		node = []byte(`{"code":"40004","msg":"unsupported"}`)
	}
	sig := signRSA(f.t, f.alipayKey, string(node))
	payload, _ := json.Marshal(map[string]any{
		responseKey: json.RawMessage(node),
		"sign":      sig,
	})
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(payload)
}

func newTestClient(t *testing.T, srv *httptest.Server, appKey *rsa.PrivateKey, alipayPub *rsa.PublicKey) *Client {
	t.Helper()
	client, err := New(Config{
		AppID:         testAppID,
		PrivateKeyPEM: privateKeyPEM(t, appKey),
		PublicKeyPEM:  publicKeyPEM(t, alipayPub),
		Endpoint:      srv.URL,
		Now:           func() time.Time { return time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func TestPageAndAppPaySignature(t *testing.T) {
	appKey := newRSAKey(t)
	alipayKey := newRSAKey(t)
	_, srv := newFakeAlipay(t, &appKey.PublicKey, alipayKey, time.Now)
	client := newTestClient(t, srv, appKey, &alipayKey.PublicKey)

	pageURL, err := client.PagePayURL(context.Background(), PagePayRequest{
		OutTradeNo: "o-1", TotalAmount: "0.01", Subject: "测试订单",
		ReturnURL: "https://example.com/return", NotifyURL: "https://example.com/notify",
	})
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(pageURL)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if q.Get("method") != "alipay.trade.page.pay" || q.Get("app_id") != testAppID {
		t.Fatalf("query = %v", q)
	}
	verifyRSA(t, &appKey.PublicKey, canonicalRequest(valuesToMap(q)), q.Get("sign"))
	var biz map[string]any
	if err := json.Unmarshal([]byte(q.Get("biz_content")), &biz); err != nil {
		t.Fatal(err)
	}
	if biz["out_trade_no"] != "o-1" || biz["total_amount"] != "0.01" || biz["product_code"] != "FAST_INSTANT_TRADE_PAY" {
		t.Fatalf("biz = %v", biz)
	}

	orderString, err := client.AppPayOrderString(context.Background(), AppPayRequest{
		OutTradeNo: "o-2", TotalAmount: "1.00", Subject: "APP 订单",
	})
	if err != nil {
		t.Fatal(err)
	}
	values, err := url.ParseQuery(orderString)
	if err != nil {
		t.Fatal(err)
	}
	if values.Get("method") != "alipay.trade.app.pay" {
		t.Fatalf("order method = %q", values.Get("method"))
	}
	verifyRSA(t, &appKey.PublicKey, canonicalRequest(valuesToMap(values)), values.Get("sign"))
}

func TestTradeAPIs(t *testing.T) {
	appKey := newRSAKey(t)
	alipayKey := newRSAKey(t)
	_, srv := newFakeAlipay(t, &appKey.PublicKey, alipayKey, time.Now)
	client := newTestClient(t, srv, appKey, &alipayKey.PublicKey)

	pre, err := client.Precreate(context.Background(), PrecreateRequest{
		OutTradeNo: "o-1", TotalAmount: "0.01", Subject: "扫码",
	})
	if err != nil {
		t.Fatal(err)
	}
	if pre.QRCode == "" {
		t.Fatalf("precreate = %+v", pre)
	}
	tx, err := client.Query(context.Background(), "o-1")
	if err != nil {
		t.Fatal(err)
	}
	if tx.TradeStatus != "TRADE_SUCCESS" || tx.TotalAmount != "0.01" {
		t.Fatalf("query = %+v", tx)
	}
	if err := client.Close(context.Background(), "o-1"); err != nil {
		t.Fatal(err)
	}
	refund, err := client.Refund(context.Background(), RefundRequest{
		OutTradeNo: "o-1", OutRequestNo: "r-1", RefundAmount: "0.01",
	})
	if err != nil {
		t.Fatal(err)
	}
	if refund.FundChange != "Y" || refund.RefundFee != "0.01" {
		t.Fatalf("refund = %+v", refund)
	}
}

func TestAPIErrorResponse(t *testing.T) {
	appKey := newRSAKey(t)
	alipayKey := newRSAKey(t)
	_, srv := newFakeAlipay(t, &appKey.PublicKey, alipayKey, time.Now)
	client := newTestClient(t, srv, appKey, &alipayKey.PublicKey)
	_, err := client.Query(context.Background(), "bad")
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Code != "40004" || apiErr.SubCode != "ACQ.TRADE_NOT_EXIST" {
		t.Fatalf("error = %#v", err)
	}
}

func TestNotifyVerification(t *testing.T) {
	appKey := newRSAKey(t)
	alipayKey := newRSAKey(t)
	_, srv := newFakeAlipay(t, &appKey.PublicKey, alipayKey, time.Now)
	client := newTestClient(t, srv, appKey, &alipayKey.PublicKey)

	form := url.Values{
		"app_id":       {testAppID},
		"out_trade_no": {"o-1"},
		"trade_no":     {"t-1"},
		"trade_status": {"TRADE_SUCCESS"},
		"total_amount": {"0.01"},
		"buyer_id":     {"buyer-1"},
		"sign_type":    {"RSA2"},
	}
	form.Set("sign", signRSA(t, alipayKey, canonicalNotify(valuesToMap(form))))
	notify, err := client.VerifyNotify(form)
	if err != nil {
		t.Fatal(err)
	}
	if notify.OutTradeNo != "o-1" || notify.TradeStatus != "TRADE_SUCCESS" || notify.TotalAmount != "0.01" {
		t.Fatalf("notify = %+v", notify)
	}

	// 篡改签名。
	bad := url.Values{}
	for k, v := range form {
		bad[k] = append([]string(nil), v...)
	}
	bad.Set("sign", "bad")
	if _, err := client.VerifyNotify(bad); !errors.Is(err, ErrSignature) {
		t.Fatalf("bad sign = %v", err)
	}
	// 合法签名但 app_id 不匹配。
	wrongApp := url.Values{}
	for k, v := range form {
		wrongApp[k] = append([]string(nil), v...)
	}
	wrongApp.Set("app_id", "other")
	wrongApp.Set("sign", signRSA(t, alipayKey, canonicalNotify(valuesToMap(wrongApp))))
	if _, err := client.VerifyNotify(wrongApp); !errors.Is(err, ErrAppID) {
		t.Fatalf("wrong app = %v", err)
	}
}

func TestResponseSignatureMissing(t *testing.T) {
	appKey := newRSAKey(t)
	alipayKey := newRSAKey(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"alipay_trade_query_response":{"code":"10000","msg":"Success"},"sign":""}`))
	}))
	defer srv.Close()
	client := newTestClient(t, srv, appKey, &alipayKey.PublicKey)
	if _, err := client.Query(context.Background(), "o-1"); !errors.Is(err, ErrSignature) {
		t.Fatalf("missing sign = %v", err)
	}
}

func TestConfigAndAmountValidation(t *testing.T) {
	appKey := newRSAKey(t)
	alipayKey := newRSAKey(t)
	base := Config{
		AppID:         testAppID,
		PrivateKeyPEM: privateKeyPEM(t, appKey),
		PublicKeyPEM:  publicKeyPEM(t, &alipayKey.PublicKey),
	}
	if _, err := New(base); err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*Config){
		func(c *Config) { c.AppID = "" },
		func(c *Config) { c.PrivateKeyPEM = "" },
		func(c *Config) { c.PublicKeyPEM = "" },
		func(c *Config) { c.SignType = "RSA" },
		func(c *Config) { c.Endpoint = "bad" },
		func(c *Config) { c.PrivateKeyPEM = "bad" },
		func(c *Config) { c.PublicKeyPEM = "bad" },
	} {
		cfg := base
		mutate(&cfg)
		if _, err := New(cfg); err == nil {
			t.Fatalf("config %+v should fail", cfg)
		}
	}
	client, _ := New(base)
	for _, amount := range []string{"", "0", "-1", "1.234", "1e3", "abc"} {
		if _, err := client.PagePayURL(context.Background(), PagePayRequest{OutTradeNo: "o", TotalAmount: amount, Subject: "s"}); err == nil {
			t.Fatalf("amount %q should fail", amount)
		}
	}
}
