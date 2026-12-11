package notify

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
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

	"github.com/rapidgo/rapidgo/metrics"
)

func TestSlack(t *testing.T) {
	var payload map[string]any
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &payload)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	sender, err := NewSlack(SlackConfig{WebhookURL: srv.URL, MaxRetries: 1, RetryBackoff: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if err := sender.Send(context.Background(), Message{Text: "hello"}); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 || payload["text"] != "hello" {
		t.Fatalf("calls=%d payload=%v", calls.Load(), payload)
	}
	if err := sender.Send(context.Background(), Message{}); err == nil {
		t.Fatal("empty message should fail")
	}
}

func TestTelegram(t *testing.T) {
	var path string
	var payload map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &payload)
	}))
	defer srv.Close()
	sender, err := NewTelegram(TelegramConfig{BotToken: "123:abc", ChatID: "42", Endpoint: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	if err := sender.Send(context.Background(), Message{Markdown: "*hi*"}); err != nil {
		t.Fatal(err)
	}
	if path != "/bot123:abc/sendMessage" || payload["chat_id"] != "42" || payload["text"] != "*hi*" || payload["parse_mode"] != "Markdown" {
		t.Fatalf("path=%q payload=%v", path, payload)
	}
	if err := sender.Send(context.Background(), Message{Text: strings.Repeat("a", 4097)}); err == nil {
		t.Fatal("long message should fail")
	}
}

func TestDiscordAndWeCom(t *testing.T) {
	var discord map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &discord)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	sender, _ := NewDiscord(DiscordConfig{WebhookURL: srv.URL})
	if err := sender.Send(context.Background(), Message{Text: "hi"}); err != nil || discord["content"] != "hi" {
		t.Fatalf("discord = %v %v", err, discord)
	}
	if err := sender.Send(context.Background(), Message{Text: strings.Repeat("x", 2001)}); err == nil {
		t.Fatal("long discord should fail")
	}

	var wecom map[string]any
	wecomSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &wecom)
	}))
	defer wecomSrv.Close()
	wecomSender, _ := NewWeCom(WeComConfig{WebhookURL: wecomSrv.URL})
	if err := wecomSender.Send(context.Background(), Message{Markdown: "**hi**"}); err != nil {
		t.Fatal(err)
	}
	if wecom["msgtype"] != "markdown" || !strings.Contains(string(mustJSON(t, wecom["markdown"])), "**hi**") {
		t.Fatalf("wecom = %v", wecom)
	}
	if err := wecomSender.Send(context.Background(), Message{Text: "plain"}); err != nil {
		t.Fatal(err)
	}
	if wecom["msgtype"] != "text" {
		t.Fatalf("wecom text = %v", wecom)
	}
}

func mustJSON(t *testing.T, value any) []byte {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestDingTalkSign(t *testing.T) {
	now := time.UnixMilli(1700000000123)
	var queryTimestamp, querySign string
	var payload map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		queryTimestamp = r.URL.Query().Get("timestamp")
		querySign = r.URL.Query().Get("sign")
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &payload)
	}))
	defer srv.Close()
	sender, err := NewDingTalk(DingTalkConfig{
		WebhookURL: srv.URL + "?access_token=token",
		Secret:     "SECsecret",
		Now:        func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := sender.Send(context.Background(), Message{Title: "告警", Markdown: "**CPU** high"}); err != nil {
		t.Fatal(err)
	}
	if queryTimestamp != strconv.FormatInt(now.UnixMilli(), 10) {
		t.Fatalf("timestamp = %q", queryTimestamp)
	}
	mac := hmac.New(sha256.New, []byte("SECsecret"))
	_, _ = mac.Write([]byte(queryTimestamp + "\nSECsecret"))
	wantSign := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	if querySign != wantSign {
		t.Fatalf("sign = %q want %q", querySign, wantSign)
	}
	if payload["msgtype"] != "markdown" {
		t.Fatalf("payload = %v", payload)
	}
}

func TestNotifyErrorsAndValidation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte("bad"))
	}))
	defer srv.Close()
	sender, _ := NewSlack(SlackConfig{WebhookURL: srv.URL})
	err := sender.Send(context.Background(), Message{Text: "x"})
	var httpErr *HTTPError
	if !errors.As(err, &httpErr) || httpErr.Status != http.StatusBadRequest || httpErr.Provider != "slack" {
		t.Fatalf("error = %v", err)
	}
	for _, test := range []struct {
		name string
		err  error
	}{
		{"slack", func() error { _, err := NewSlack(SlackConfig{}); return err }()},
		{"telegram token", func() error { _, err := NewTelegram(TelegramConfig{ChatID: "1"}); return err }()},
		{"telegram chat", func() error { _, err := NewTelegram(TelegramConfig{BotToken: "1:a"}); return err }()},
		{"discord", func() error { _, err := NewDiscord(DiscordConfig{}); return err }()},
		{"wecom", func() error { _, err := NewWeCom(WeComConfig{}); return err }()},
		{"dingtalk", func() error { _, err := NewDingTalk(DingTalkConfig{}); return err }()},
	} {
		if test.err == nil {
			t.Fatalf("%s should fail", test.name)
		}
	}
	if _, err := NewSlack(SlackConfig{WebhookURL: srv.URL, MaxRetries: -1}); err == nil {
		t.Fatal("negative retries should fail")
	}
}

func TestNotifyBlocksPrivateNetworks(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	sender, err := NewSlack(SlackConfig{WebhookURL: srv.URL, BlockPrivateNetworks: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := sender.Send(context.Background(), Message{Text: "hello"}); err == nil {
		t.Fatal("private notify endpoint should be blocked")
	}
	if hits.Load() != 0 {
		t.Fatal("blocked notification reached target")
	}
	if _, err := NewSlack(SlackConfig{WebhookURL: srv.URL, BlockPrivateNetworks: true,
		HTTPClient: &http.Client{}}); err == nil {
		t.Fatal("custom HTTPClient with SSRF blocking should be rejected")
	}
}

func TestNotifyAllowedHosts(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	allowed, err := NewSlack(SlackConfig{WebhookURL: srv.URL, AllowedHosts: []string{"127.0.0.1"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := allowed.Send(context.Background(), Message{Text: "hello"}); err != nil {
		t.Fatal(err)
	}
	blocked, err := NewSlack(SlackConfig{WebhookURL: srv.URL, AllowedHosts: []string{"example.com"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := blocked.Send(context.Background(), Message{Text: "hello"}); err == nil {
		t.Fatal("non-allowlisted notification host should fail")
	}
}

func TestNotifyBlockedCallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	defer srv.Close()
	var host, reason string
	sender, err := NewSlack(SlackConfig{
		WebhookURL: srv.URL, BlockPrivateNetworks: true,
		OnBlocked: func(gotHost, gotReason string) { host, reason = gotHost, gotReason },
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := sender.Send(context.Background(), Message{Text: "hi"}); err == nil {
		t.Fatal("expected blocked notification")
	}
	if host != "127.0.0.1" || reason != "private_address" {
		t.Fatalf("callback = %q/%q", host, reason)
	}
}

func TestNotifyMetrics(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	registry := metrics.New("test")
	sender, err := NewSlack(SlackConfig{WebhookURL: srv.URL, Metrics: registry})
	if err != nil {
		t.Fatal(err)
	}
	if err := sender.Send(context.Background(), Message{Text: "hi"}); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	registry.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := rec.Body.String()
	if !strings.Contains(body, `test_notify_deliveries_total{provider="slack",result="ok"} 1`) ||
		!strings.Contains(body, `test_notify_duration_seconds_count{provider="slack"} 1`) {
		t.Fatalf("notify metrics missing:\n%s", body)
	}
}

func TestNotifyErrorReasonMetric(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	registry := metrics.New("test")
	sender, err := NewSlack(SlackConfig{WebhookURL: srv.URL, Metrics: registry, MaxRetries: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := sender.Send(context.Background(), Message{Text: "hi"}); err == nil {
		t.Fatal("expected failure")
	}
	rec := httptest.NewRecorder()
	registry.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if !strings.Contains(rec.Body.String(), `test_notify_errors_total{provider="slack",reason="http_5xx"} 1`) {
		t.Fatalf("error reason metric missing:\n%s", rec.Body.String())
	}
}
