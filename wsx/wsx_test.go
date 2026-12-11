package wsx_test

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/websocket"

	"github.com/rapidgo/rapidgo/wsx"
)

type countingHandler struct {
	mu         sync.Mutex
	hub        *wsx.Hub
	connected  int
	disconnect int
	msgs       []wsx.Message
}

func (h *countingHandler) OnConnect(c *wsx.Conn) error {
	if c.UserID == "" {
		return errReject{}
	}
	h.mu.Lock()
	h.connected++
	h.mu.Unlock()
	return nil
}

type errReject struct{}

func (errReject) Error() string { return "uid required" }

func (h *countingHandler) OnMessage(c *wsx.Conn, m wsx.Message) {
	switch m.Type {
	case "join":
		h.hub.JoinRoom(c, m.Room)
	case "leave":
		h.hub.LeaveRoom(c, m.Room)
	}
	h.mu.Lock()
	h.msgs = append(h.msgs, m)
	h.mu.Unlock()
}

func (h *countingHandler) OnDisconnect(c *wsx.Conn, rooms []string) {
	h.mu.Lock()
	h.disconnect++
	h.mu.Unlock()
}

func setupWS(t *testing.T) (*wsx.Server, *httptest.Server, *countingHandler) {
	t.Helper()
	h := &countingHandler{}
	s := wsx.NewServer(nil, h)
	h.hub = s.Hub()
	ts := httptest.NewServer(s)
	t.Cleanup(ts.Close)
	return s, ts, h
}

func dialWS(t *testing.T, ts *httptest.Server, uid string) *websocket.Conn {
	t.Helper()
	url := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws?uid=" + uid
	c, _, err := websocket.DefaultDialer.Dial(url, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func TestHubJoinBroadcastRooms(t *testing.T) {
	s, ts, h := setupWS(t)
	alice := dialWS(t, ts, "alice")
	bob := dialWS(t, ts, "bob")

	// 加入房间
	_ = alice.WriteJSON(wsx.Message{Type: "join", Room: "lobby"})
	_ = bob.WriteJSON(wsx.Message{Type: "join", Room: "lobby"})
	time.Sleep(100 * time.Millisecond)

	if s.Hub().RoomCount("lobby") != 2 {
		t.Fatalf("room count: %d", s.Hub().RoomCount("lobby"))
	}

	// 广播（跳过 alice）
	broadcast := wsx.Message{Type: "notice", Room: "lobby", Data: json.RawMessage(`{"n":1}`)}
	raw, _ := json.Marshal(broadcast)
	s.Hub().BroadcastRoom("lobby", raw, "")

	deadline := time.After(2 * time.Second)
	for {
		h.mu.Lock()
		n := len(h.msgs)
		h.mu.Unlock()
		if n >= 2 {
			break
		}
		select {
		case <-deadline:
			t.Fatal("broadcast not delivered to both")
		default:
			time.Sleep(10 * time.Millisecond)
		}
	}

	// bob 离开
	_ = bob.WriteJSON(wsx.Message{Type: "leave", Room: "lobby"})
	time.Sleep(100 * time.Millisecond)
	if s.Hub().RoomCount("lobby") != 1 {
		t.Fatalf("after leave: %d", s.Hub().RoomCount("lobby"))
	}

	// 广播全部 + 停机清理
	s.Hub().BroadcastAll(raw)
	s.CloseAll()
	if s.Hub().OnlineCount() != 0 {
		t.Fatalf("online after close: %d", s.Hub().OnlineCount())
	}
}

func TestConnRejectWithoutUID(t *testing.T) {
	// 拒绝发生在升级之后：Dial 成功，随后服务端发送 close frame 关闭连接
	_, ts, _ := setupWS(t)
	url := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	c, _, err := websocket.DefaultDialer.Dial(url, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, _, err = c.ReadMessage()
	if err == nil {
		t.Fatal("expected close after rejection")
	}
	_, ok := err.(*websocket.CloseError)
	if !ok {
		t.Fatalf("expected close error, got %v", err)
	}
}
