package logx

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
)

func capture(t *testing.T, fn func(l *slog.Logger)) string {
	t.Helper()
	var buf bytes.Buffer
	l := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	fn(l)
	return buf.String()
}

func TestComponentAndContext(t *testing.T) {
	out := capture(t, func(l *slog.Logger) {
		Component(l, "http").Info("listening", "addr", ":8080")
	})
	if !strings.Contains(out, "comp=http") || !strings.Contains(out, "addr=:8080") {
		t.Fatalf("component fields missing: %s", out)
	}
}

func TestIntoFromContext(t *testing.T) {
	var buf bytes.Buffer
	l := slog.New(slog.NewTextHandler(&buf, nil))
	ctx := IntoContext(context.Background(), l.With("req_id", "abc123"))
	FromContext(ctx).Info("handled")
	if !strings.Contains(buf.String(), "req_id=abc123") {
		t.Fatalf("request logger not propagated: %s", buf.String())
	}
	if FromContext(context.Background()) == nil {
		t.Fatal("fallback logger should never be nil")
	}
}
