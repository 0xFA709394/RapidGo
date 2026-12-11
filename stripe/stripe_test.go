package stripe

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func stripeTestClient(t *testing.T, handler http.HandlerFunc) (*Client, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	client, err := New(Config{SecretKey: "sk_test", WebhookSecret: "whsec_test", Endpoint: srv.URL + "/v1", HTTPClient: srv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	return client, srv
}

func TestPaymentIntentLifecycle(t *testing.T) {
	var lastForm url.Values
	var idempotency string
	client, _ := stripeTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sk_test" {
			t.Errorf("authorization = %q", r.Header.Get("Authorization"))
		}
		idempotency = r.Header.Get("Idempotency-Key")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/payment_intents":
			data, _ := io.ReadAll(r.Body)
			lastForm, _ = url.ParseQuery(string(data))
			_, _ = w.Write([]byte(`{"id":"pi_1","amount":1000,"currency":"usd","status":"requires_payment_method","client_secret":"secret","metadata":{"order_id":"o-1"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/payment_intents/pi_1":
			_, _ = w.Write([]byte(`{"id":"pi_1","amount":1000,"currency":"usd","status":"succeeded"}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/capture"):
			_, _ = w.Write([]byte(`{"id":"pi_1","status":"succeeded","amount_received":1000}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/cancel"):
			_, _ = w.Write([]byte(`{"id":"pi_1","status":"canceled"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	intent, err := client.CreatePaymentIntent(context.Background(), PaymentIntentParams{
		Amount: 1000, Currency: "USD", Customer: "cus_1", Description: "Order",
		Confirm: true, AutomaticPaymentMethods: true, Metadata: map[string]string{"order_id": "o-1"},
		IdempotencyKey: "idem-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if intent.ID != "pi_1" || intent.Status != "requires_payment_method" || len(intent.Raw) == 0 {
		t.Fatalf("intent = %+v", intent)
	}
	if idempotency != "idem-1" || lastForm.Get("amount") != "1000" || lastForm.Get("currency") != "usd" ||
		lastForm.Get("confirm") != "true" || lastForm.Get("automatic_payment_methods[enabled]") != "true" ||
		lastForm.Get("metadata[order_id]") != "o-1" {
		t.Fatalf("idempotency=%q form=%v", idempotency, lastForm)
	}
	got, err := client.RetrievePaymentIntent(context.Background(), "pi_1")
	if err != nil || got.Status != "succeeded" {
		t.Fatalf("retrieve = %+v, %v", got, err)
	}
	captured, err := client.CapturePaymentIntent(context.Background(), "pi_1", 1000, "")
	if err != nil || captured.AmountReceived != 1000 {
		t.Fatalf("capture = %+v, %v", captured, err)
	}
	canceled, err := client.CancelPaymentIntent(context.Background(), "pi_1", "")
	if err != nil || canceled.Status != "canceled" {
		t.Fatalf("cancel = %+v, %v", canceled, err)
	}
}

func TestRefundAndAPIError(t *testing.T) {
	client, _ := stripeTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/refunds":
			data, _ := io.ReadAll(r.Body)
			form, _ := url.ParseQuery(string(data))
			if form.Get("payment_intent") != "pi_1" || form.Get("amount") != "500" || form.Get("metadata[reason]") != "test" {
				t.Errorf("refund form = %v", form)
			}
			_, _ = w.Write([]byte(`{"id":"re_1","amount":500,"currency":"usd","status":"succeeded","payment_intent":"pi_1","metadata":{"reason":"test"}}`))
		case "/v1/refunds/re_1":
			_, _ = w.Write([]byte(`{"id":"re_1","amount":500,"status":"succeeded"}`))
		default:
			w.WriteHeader(http.StatusPaymentRequired)
			_, _ = w.Write([]byte(`{"error":{"type":"card_error","code":"card_declined","param":"payment_method","message":"declined"}}`))
		}
	})
	refund, err := client.CreateRefund(context.Background(), RefundParams{
		PaymentIntent: "pi_1", Amount: 500, Metadata: map[string]string{"reason": "test"},
	})
	if err != nil || refund.ID != "re_1" || refund.Amount != 500 || len(refund.Raw) == 0 {
		t.Fatalf("refund = %+v, %v", refund, err)
	}
	got, err := client.RetrieveRefund(context.Background(), "re_1")
	if err != nil || got.Status != "succeeded" {
		t.Fatalf("retrieve refund = %+v, %v", got, err)
	}
	_, err = client.CreatePaymentIntent(context.Background(), PaymentIntentParams{Amount: 100, Currency: "usd"})
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusPaymentRequired || apiErr.Code != "card_declined" {
		t.Fatalf("api error = %v", err)
	}
}

func TestStripeRetry(t *testing.T) {
	var calls atomic.Int32
	client, _ := stripeTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":{"type":"api_error","message":"try later"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":"pi_1","status":"succeeded"}`))
	})
	client.retries = 1
	client.backoff = time.Millisecond
	if _, err := client.RetrievePaymentIntent(context.Background(), "pi_1"); err != nil || calls.Load() != 2 {
		t.Fatalf("retry err=%v calls=%d", err, calls.Load())
	}
}

func TestStripeValidation(t *testing.T) {
	if _, err := New(Config{}); err == nil {
		t.Fatal("missing secret should fail")
	}
	if _, err := New(Config{SecretKey: "k", Endpoint: "ftp://x"}); err == nil {
		t.Fatal("bad endpoint should fail")
	}
	client, _ := stripeTestClient(t, func(w http.ResponseWriter, r *http.Request) {})
	if _, err := client.CreatePaymentIntent(context.Background(), PaymentIntentParams{Amount: 0, Currency: "usd"}); err == nil {
		t.Fatal("zero amount should fail")
	}
	if _, err := client.CreatePaymentIntent(context.Background(), PaymentIntentParams{Amount: 1}); err == nil {
		t.Fatal("empty currency should fail")
	}
	if _, err := client.CreateRefund(context.Background(), RefundParams{}); err == nil {
		t.Fatal("empty refund should fail")
	}
	if _, err := client.RetrievePaymentIntent(context.Background(), ""); err == nil {
		t.Fatal("empty id should fail")
	}
}

func webhookSignature(secret string, timestamp int64, payload []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(strconv.FormatInt(timestamp, 10)))
	_, _ = mac.Write([]byte("."))
	_, _ = mac.Write(payload)
	return "t=" + strconv.FormatInt(timestamp, 10) + ",v1=" + hex.EncodeToString(mac.Sum(nil))
}

func TestVerifyWebhook(t *testing.T) {
	client, _ := stripeTestClient(t, func(w http.ResponseWriter, r *http.Request) {})
	payload := []byte(`{"id":"evt_1","type":"payment_intent.succeeded","created":1700000000,"data":{"object":{"id":"pi_1"}}}`)
	now := time.Now().Unix()
	header := webhookSignature("whsec_test", now, payload)
	event, err := client.VerifyWebhook(payload, header, 5*time.Minute)
	if err != nil || event.ID != "evt_1" || event.Type != "payment_intent.succeeded" {
		t.Fatalf("event = %+v, %v", event, err)
	}
	if !strings.Contains(string(event.Data.Object), `"pi_1"`) {
		t.Fatalf("data = %s", event.Data.Object)
	}
	if _, err := client.VerifyWebhook(payload, "t="+fmt.Sprint(now)+",v1=bad", 5*time.Minute); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("bad signature = %v", err)
	}
	if _, err := client.VerifyWebhook(payload, header, time.Nanosecond); !errors.Is(err, ErrExpiredSignature) {
		t.Fatalf("expired = %v", err)
	}
	// 多个 v1 中任意一个有效即可。
	valid := webhookSignature("whsec_test", now, payload)
	if _, err := client.VerifyWebhook(payload, "t="+fmt.Sprint(now)+",v1=bad,"+strings.SplitN(valid, ",", 2)[1], 5*time.Minute); err != nil {
		t.Fatalf("multi v1 = %v", err)
	}
	if _, err := client.VerifyWebhook(payload, "v1=bad", 5*time.Minute); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("missing timestamp = %v", err)
	}
}
