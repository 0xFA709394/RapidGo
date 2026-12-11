package im_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rapidgo/rapidgo/websocket"

	"github.com/rapidgo/rapidgo/config"
	"github.com/rapidgo/rapidgo/im"
	"github.com/rapidgo/rapidgo/mq"
)

func TestIMAllowedOrigins(t *testing.T) {
	srv := im.NewServer(config.IM{Enabled: true, Path: "/im/ws"}, mq.NewMemoryBus(nil), testLogger(),
		im.WithAllowedOrigins("https://app.example.com"))
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	url := "ws" + strings.TrimPrefix(ts.URL, "http") + "/im/ws?uid=alice"

	header := http.Header{"Origin": []string{"https://evil.example.com"}}
	if conn, _, err := websocket.DefaultDialer.Dial(url, header); err == nil {
		_ = conn.Close()
		t.Fatal("cross-site IM handshake should be rejected")
	}
	header.Set("Origin", "https://app.example.com")
	conn, _, err := websocket.DefaultDialer.Dial(url, header)
	if err != nil {
		t.Fatalf("allowlisted IM origin: %v", err)
	}
	_ = conn.Close()
}
