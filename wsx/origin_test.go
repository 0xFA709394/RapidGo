package wsx_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rapidgo/rapidgo/websocket"

	"github.com/rapidgo/rapidgo/wsx"
)

func dialWSOrigin(ts *httptest.Server, origin string) (*websocket.Conn, error) {
	url := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws?uid=alice"
	header := http.Header{}
	if origin != "" {
		header.Set("Origin", origin)
	}
	conn, _, err := websocket.DefaultDialer.Dial(url, header)
	return conn, err
}

func TestWebSocketDefaultsToSameOrigin(t *testing.T) {
	_, ts, _ := setupWS(t)
	if conn, err := dialWSOrigin(ts, "https://evil.example.com"); err == nil {
		_ = conn.Close()
		t.Fatal("cross-site WebSocket handshake should be rejected by default")
	}
	conn, err := dialWSOrigin(ts, ts.URL)
	if err != nil {
		t.Fatalf("same-origin handshake: %v", err)
	}
	_ = conn.Close()
	if conn, err := dialWSOrigin(ts, ""); err == nil {
		_ = conn.Close()
	} else {
		t.Fatalf("non-browser handshake without Origin: %v", err)
	}
}

func TestWebSocketAllowedOrigins(t *testing.T) {
	h := &countingHandler{}
	s := wsx.NewServer(nil, h, wsx.WithAllowedOrigins("https://app.example.com"))
	h.hub = s.Hub()
	ts := httptest.NewServer(s)
	t.Cleanup(ts.Close)

	if conn, err := dialWSOrigin(ts, "https://evil.example.com"); err == nil {
		_ = conn.Close()
		t.Fatal("origin outside allowlist should be rejected")
	}
	conn, err := dialWSOrigin(ts, "https://app.example.com")
	if err != nil {
		t.Fatalf("allowlisted origin: %v", err)
	}
	_ = conn.Close()
	if conn, err := dialWSOrigin(ts, ""); err == nil {
		_ = conn.Close()
	} else {
		t.Fatalf("empty Origin should remain allowed: %v", err)
	}
}

func TestWebSocketCustomOriginCheck(t *testing.T) {
	h := &countingHandler{}
	s := wsx.NewServer(nil, h, wsx.WithOriginCheck(func(r *http.Request) bool {
		return r.Header.Get("Origin") == "https://custom.example.com"
	}))
	h.hub = s.Hub()
	ts := httptest.NewServer(s)
	t.Cleanup(ts.Close)

	if conn, err := dialWSOrigin(ts, ts.URL); err == nil {
		_ = conn.Close()
		t.Fatal("custom origin check should reject same-origin URL not matching rule")
	}
	conn, err := dialWSOrigin(ts, "https://custom.example.com")
	if err != nil {
		t.Fatalf("custom allowed origin: %v", err)
	}
	_ = conn.Close()
}
