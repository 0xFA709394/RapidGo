package wsx_test

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/wsx"
)

func TestWebSocketReadLimit(t *testing.T) {
	h := &countingHandler{}
	s := wsx.NewServer(nil, h, wsx.WithReadLimit(64))
	h.hub = s.Hub()
	ts := httptest.NewServer(s)
	t.Cleanup(ts.Close)
	conn := dialWS(t, ts, "alice")
	payload := json.RawMessage(`"` + strings.Repeat("x", 128) + `"`)
	if err := conn.WriteJSON(wsx.Message{Type: "chat", Data: payload}); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(time.Second))
	if _, _, err := conn.ReadMessage(); err == nil {
		t.Fatal("oversized message should close the connection")
	}
	deadline := time.Now().Add(time.Second)
	for s.Hub().OnlineCount() != 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if s.Hub().OnlineCount() != 0 {
		t.Fatal("connection should be removed after read limit violation")
	}
}

func TestWebSocketInvalidOptionsKeepSafeDefaults(t *testing.T) {
	h := &countingHandler{}
	s := wsx.NewServer(nil, h,
		wsx.WithReadLimit(0), wsx.WithPing(0, 0), wsx.WithPing(-time.Second, -time.Second))
	h.hub = s.Hub()
	ts := httptest.NewServer(s)
	t.Cleanup(ts.Close)
	conn := dialWS(t, ts, "alice")
	if err := conn.WriteJSON(wsx.Message{Type: "join", Room: "lobby"}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for s.Hub().RoomCount("lobby") != 1 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if s.Hub().RoomCount("lobby") != 1 {
		t.Fatal("connection should process messages with safe default options")
	}
}
