package mailer

import (
	"context"
	"encoding/base64"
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

func httpMessage() Message {
	return Message{
		From:    "Shop <shop@example.com>",
		To:      []string{"Alice <alice@example.com>"},
		Cc:      []string{"cc@example.com"},
		Bcc:     []string{"bcc@example.com"},
		ReplyTo: "support@example.com",
		Subject: "Order paid",
		Text:    "Your order is paid.",
		HTML:    "<p>Your order is paid.</p>",
		Headers: map[string]string{"X-Order-ID": "o-1"},
		Attachments: []Attachment{{
			Filename: "invoice.txt", ContentType: "text/plain", Data: []byte("invoice"),
		}},
	}
}

func TestSendGridSender(t *testing.T) {
	var gotAuth string
	var gotPayload struct {
		Personalizations []struct {
			To  []struct{ Email, Name string } `json:"to"`
			Cc  []struct{ Email, Name string } `json:"cc"`
			Bcc []struct{ Email, Name string } `json:"bcc"`
		} `json:"personalizations"`
		From        struct{ Email, Name string }   `json:"from"`
		Subject     string                         `json:"subject"`
		Content     []struct{ Type, Value string } `json:"content"`
		ReplyTo     struct{ Email, Name string }   `json:"reply_to"`
		Headers     map[string]string              `json:"headers"`
		Attachments []struct {
			Content, Filename, Type, Disposition string
		} `json:"attachments"`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&gotPayload)
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()

	sender, err := NewSendGrid(SendGridConfig{
		APIKey: "sg-key", Endpoint: srv.URL, From: "default@example.com",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := sender.Send(context.Background(), httpMessage()); err != nil {
		t.Fatal(err)
	}
	if gotAuth != "Bearer sg-key" {
		t.Fatalf("auth = %q", gotAuth)
	}
	if gotPayload.From.Email != "shop@example.com" || gotPayload.From.Name != "Shop" ||
		gotPayload.Subject != "Order paid" || gotPayload.Headers["X-Order-ID"] != "o-1" ||
		gotPayload.ReplyTo.Email != "support@example.com" {
		t.Fatalf("payload = %+v", gotPayload)
	}
	if len(gotPayload.Personalizations) != 1 || gotPayload.Personalizations[0].To[0].Email != "alice@example.com" ||
		gotPayload.Personalizations[0].Cc[0].Email != "cc@example.com" ||
		gotPayload.Personalizations[0].Bcc[0].Email != "bcc@example.com" {
		t.Fatalf("personalization = %+v", gotPayload.Personalizations)
	}
	if len(gotPayload.Content) != 2 || gotPayload.Content[0].Type != "text/plain" || gotPayload.Content[1].Type != "text/html" {
		t.Fatalf("content = %+v", gotPayload.Content)
	}
	if len(gotPayload.Attachments) != 1 || gotPayload.Attachments[0].Filename != "invoice.txt" ||
		gotPayload.Attachments[0].Disposition != "attachment" {
		t.Fatalf("attachments = %+v", gotPayload.Attachments)
	}
	data, err := base64.StdEncoding.DecodeString(gotPayload.Attachments[0].Content)
	if err != nil || string(data) != "invoice" {
		t.Fatalf("attachment data = %q, %v", data, err)
	}
}

func TestSendGridRetryAndError(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()
	sender, _ := NewSendGrid(SendGridConfig{APIKey: "k", Endpoint: srv.URL, From: "from@example.com", MaxRetries: 1, RetryBackoff: time.Millisecond})
	if err := sender.Send(context.Background(), Message{To: []string{"a@example.com"}, Subject: "s", Text: "t"}); err != nil || calls.Load() != 2 {
		t.Fatalf("retry = %v calls=%d", err, calls.Load())
	}

	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte("bad request"))
	}))
	defer bad.Close()
	sender, _ = NewSendGrid(SendGridConfig{APIKey: "k", Endpoint: bad.URL, From: "from@example.com"})
	err := sender.Send(context.Background(), Message{To: []string{"a@example.com"}, Subject: "s", Text: "t"})
	var httpErr *HTTPError
	if !errors.As(err, &httpErr) || httpErr.Status != http.StatusBadRequest || !strings.Contains(httpErr.Body, "bad") {
		t.Fatalf("error = %v", err)
	}
}

func TestSendGridValidation(t *testing.T) {
	if _, err := NewSendGrid(SendGridConfig{}); err == nil {
		t.Fatal("missing key should fail")
	}
	if _, err := NewSendGrid(SendGridConfig{APIKey: "k", Endpoint: "ftp://x"}); err == nil {
		t.Fatal("bad endpoint should fail")
	}
	if _, err := NewSendGrid(SendGridConfig{APIKey: "k", MaxRetries: -1}); err == nil {
		t.Fatal("negative retries should fail")
	}
	sender, _ := NewSendGrid(SendGridConfig{APIKey: "k", Endpoint: "http://127.0.0.1:1"})
	if err := sender.Send(context.Background(), Message{}); err == nil {
		t.Fatal("invalid message should fail")
	}
}

func TestMailgunSender(t *testing.T) {
	var calls atomic.Int32
	var gotUser, gotPass string
	var gotPath string
	var gotFields map[string][]string
	var attachmentData []byte
	var attachmentName string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		gotUser, gotPass, _ = r.BasicAuth()
		gotPath = r.URL.Path
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Errorf("parse form: %v", err)
			return
		}
		gotFields = r.MultipartForm.Value
		files := r.MultipartForm.File["attachment"]
		if len(files) == 1 {
			attachmentName = files[0].Filename
			file, err := files[0].Open()
			if err == nil {
				attachmentData, _ = io.ReadAll(file)
				_ = file.Close()
			}
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	sender, err := NewMailgun(MailgunConfig{
		Domain: "example.com", APIKey: "mg-key", Endpoint: srv.URL,
		From: "default@example.com", MaxRetries: 1, RetryBackoff: time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := sender.Send(context.Background(), httpMessage()); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 || gotUser != "api" || gotPass != "mg-key" {
		t.Fatalf("calls=%d auth=%q/%q", calls.Load(), gotUser, gotPass)
	}
	if gotPath != "/v3/example.com/messages" {
		t.Fatalf("path = %q", gotPath)
	}
	if !strings.Contains(gotFields["from"][0], "shop@example.com") || gotFields["subject"][0] != "Order paid" ||
		gotFields["h:X-Order-ID"][0] != "o-1" || !strings.Contains(gotFields["h:Reply-To"][0], "support@example.com") {
		t.Fatalf("fields = %+v", gotFields)
	}
	if attachmentName != "invoice.txt" || string(attachmentData) != "invoice" {
		t.Fatalf("attachment = %q %q", attachmentName, attachmentData)
	}
}

func TestMailgunValidationAndError(t *testing.T) {
	if _, err := NewMailgun(MailgunConfig{}); err == nil {
		t.Fatal("missing config should fail")
	}
	if _, err := NewMailgun(MailgunConfig{Domain: "d", APIKey: "k", Endpoint: "ftp://x"}); err == nil {
		t.Fatal("bad endpoint should fail")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte("unauthorized"))
	}))
	defer srv.Close()
	sender, _ := NewMailgun(MailgunConfig{Domain: "d", APIKey: "k", Endpoint: srv.URL, From: "from@example.com"})
	err := sender.Send(context.Background(), Message{To: []string{"a@example.com"}, Subject: "s", Text: "t"})
	var httpErr *HTTPError
	if !errors.As(err, &httpErr) || httpErr.Status != http.StatusUnauthorized || httpErr.Provider != "mailgun" {
		t.Fatalf("error = %v", err)
	}
}

func TestHTTPMailerContextCancel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(100 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	sender, _ := NewSendGrid(SendGridConfig{APIKey: "k", Endpoint: srv.URL, From: "from@example.com"})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := sender.Send(ctx, Message{To: []string{"a@example.com"}, Subject: "s", Text: "t"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel = %v", err)
	}
}

func TestSendGridNetworkPolicy(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()
	sender, err := NewSendGrid(SendGridConfig{
		APIKey: "k", Endpoint: srv.URL, From: "from@example.com",
		AllowedHosts: []string{"127.0.0.1"}, MaxRetries: 0,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := sender.Send(context.Background(), httpMessage()); err != nil {
		t.Fatal(err)
	}
	if _, err := NewSendGrid(SendGridConfig{
		APIKey: "k", Endpoint: srv.URL, From: "from@example.com",
		AllowedHosts: []string{"example.com"},
	}); err == nil {
		t.Fatal("non-allowlisted mailer endpoint should fail")
	}
	if _, err := NewSendGrid(SendGridConfig{
		APIKey: "k", Endpoint: srv.URL, From: "from@example.com",
		AllowedHosts: []string{"127.0.0.1"}, HTTPClient: &http.Client{},
	}); err == nil {
		t.Fatal("custom client with allowlist should be rejected")
	}
	blocked, err := NewSendGrid(SendGridConfig{
		APIKey: "k", Endpoint: srv.URL, From: "from@example.com",
		BlockPrivateNetworks: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := blocked.Send(context.Background(), httpMessage()); err == nil {
		t.Fatal("private mailer endpoint should be blocked")
	}
}

func TestMailerBlockedCallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	defer srv.Close()
	var host, reason string
	sender, err := NewSendGrid(SendGridConfig{
		APIKey: "k", Endpoint: srv.URL, From: "from@example.com",
		BlockPrivateNetworks: true,
		OnBlocked:            func(gotHost, gotReason string) { host, reason = gotHost, gotReason },
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := sender.Send(context.Background(), httpMessage()); err == nil {
		t.Fatal("expected blocked mailer endpoint")
	}
	if host != "127.0.0.1" || reason != "private_address" {
		t.Fatalf("callback = %q/%q", host, reason)
	}
}

func TestMailerMetrics(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()
	registry := metrics.New("test")
	sender, err := NewSendGrid(SendGridConfig{
		APIKey: "k", Endpoint: srv.URL, From: "from@example.com", Metrics: registry,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := sender.Send(context.Background(), httpMessage()); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	registry.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := rec.Body.String()
	if !strings.Contains(body, `test_mail_deliveries_total{provider="sendgrid",result="ok"} 1`) {
		t.Fatalf("mail metrics missing:\n%s", body)
	}
}

func TestMailerErrorReasonMetric(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	registry := metrics.New("test")
	sender, err := NewSendGrid(SendGridConfig{
		APIKey: "k", Endpoint: srv.URL, From: "from@example.com", Metrics: registry, MaxRetries: 0,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := sender.Send(context.Background(), httpMessage()); err == nil {
		t.Fatal("expected failure")
	}
	rec := httptest.NewRecorder()
	registry.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if !strings.Contains(rec.Body.String(), `test_mail_errors_total{provider="sendgrid",reason="http_5xx"} 1`) {
		t.Fatalf("error reason metric missing:\n%s", rec.Body.String())
	}
}
