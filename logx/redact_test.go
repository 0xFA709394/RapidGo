package logx_test

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/rapidgo/rapidgo/logx"
)

func TestRedactLogger(t *testing.T) {
	var buffer bytes.Buffer
	logger := logx.RedactLogger(slog.New(slog.NewJSONHandler(&buffer, nil)))
	logger = logger.With(slog.String("password", "plain-secret"))
	logger = logger.WithGroup("auth")
	logger.Info("login",
		"token", "token-secret",
		"url", "https://example.com/callback?code=ok&access_token=url-secret",
		"safe", "visible",
	)
	var output map[string]any
	if err := json.Unmarshal(buffer.Bytes(), &output); err != nil {
		t.Fatal(err)
	}
	if output["password"] != logx.Redacted {
		t.Fatalf("password = %#v", output["password"])
	}
	auth, ok := output["auth"].(map[string]any)
	if !ok || auth["token"] != logx.Redacted || auth["safe"] != "visible" {
		t.Fatalf("auth group = %#v", output["auth"])
	}
	redactedURL := auth["url"].(string)
	if strings.Contains(redactedURL, "url-secret") || !strings.Contains(redactedURL, "code=ok") {
		t.Fatalf("URL = %q", redactedURL)
	}
	parsed, _ := url.Parse(redactedURL)
	if parsed.Query().Get("access_token") != logx.Redacted {
		t.Fatalf("URL query = %#v", parsed.Query())
	}
}

func TestRedactURLAndHeader(t *testing.T) {
	raw := "https://example.com/callback?token=secret&code=ok"
	redacted := logx.RedactURL(raw)
	if strings.Contains(redacted, "secret") {
		t.Fatalf("RedactURL = %q", redacted)
	}
	parsed, _ := url.Parse(redacted)
	if parsed.Query().Get("code") != "ok" || parsed.Query().Get("token") != logx.Redacted {
		t.Fatalf("query = %#v", parsed.Query())
	}
	header := http.Header{}
	header.Set("Authorization", "Bearer secret")
	header.Set("X-Request-ID", "req-1")
	clone := logx.RedactHeader(header)
	if clone.Get("Authorization") != logx.Redacted || clone.Get("X-Request-ID") != "req-1" || header.Get("Authorization") != "Bearer secret" {
		t.Fatalf("header = %#v, original = %#v", clone, header)
	}
}

func TestSensitiveKeyMatching(t *testing.T) {
	for _, key := range []string{"Password", "access_token", "api-key", "client.secret", "Set-Cookie"} {
		if !logx.IsSensitiveKey(key) {
			t.Fatalf("%q should be sensitive", key)
		}
	}
	if logx.IsSensitiveKey("tokenizer") || logx.IsSensitiveKey("request_id") {
		t.Fatal("unrelated keys should not be sensitive")
	}
	if logx.RedactLogger(nil) != nil {
		t.Fatal("nil logger should stay nil")
	}
}
