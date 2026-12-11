package im_test

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/httpx"

	"github.com/rapidgo/rapidgo/websocket"

	"github.com/rapidgo/rapidgo/config"
	"github.com/rapidgo/rapidgo/im"
	"github.com/rapidgo/rapidgo/mq"
	"github.com/rapidgo/rapidgo/orm"
)

type quiet struct{}

func (quiet) Write(p []byte) (int, error) { return len(p), nil }

func testLogger() *slog.Logger { return slog.New(slog.NewTextHandler(quiet{}, nil)) }

func newIM(t *testing.T, withStore bool) (*im.Server, *httptest.Server) {
	t.Helper()
	bus := mq.NewMemoryBus(nil)
	opts := []im.Option{}
	if withStore {
		db, err := orm.Open(config.DB{
			Enabled: true, Driver: "sqlite",
			DSN:         filepath.Join(t.TempDir(), "im.db"),
			AutoMigrate: true,
		}, testLogger())
		if err != nil {
			t.Fatal(err)
		}
		if err := db.AutoMigrate(&im.StoredMessage{}).Start(context.Background()); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Stop(context.Background()) })
		opts = append(opts, im.WithStore(im.NewGORMMessageStore(db.DB)))
	}
	cfg := config.IM{Enabled: true, Path: "/im/ws", History: withStore, MaxHistoryPerRoom: 50}
	srv := im.NewServer(cfg, bus, testLogger(), opts...)
	ctx := context.Background()
	if err := srv.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Stop(ctx) })
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return srv, ts
}

func dialIM(t *testing.T, ts *httptest.Server, uid string) *websocket.Conn {
	t.Helper()
	url := "ws" + strings.TrimPrefix(ts.URL, "http") + "/im/ws?uid=" + uid
	conn, _, err := websocket.DefaultDialer.Dial(url, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func readMsg(t *testing.T, c *websocket.Conn, timeout time.Duration) imMessage {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(timeout))
	var m imMessage
	if err := c.ReadJSON(&m); err != nil {
		t.Fatalf("read: %v", err)
	}
	return m
}

type imMessage struct {
	Type string          `json:"type"`
	Room string          `json:"room,omitempty"`
	To   string          `json:"to,omitempty"`
	From string          `json:"from,omitempty"`
	Data json.RawMessage `json:"data,omitempty"`
}

func TestIMJoinChatBroadcast(t *testing.T) {
	_, ts := newIM(t, false)
	alice := dialIM(t, ts, "alice")
	bob := dialIM(t, ts, "bob")

	// 两人加入同一房间
	_ = alice.WriteJSON(imMessage{Type: im.TypeJoin, Room: "r1"})
	_ = bob.WriteJSON(imMessage{Type: im.TypeJoin, Room: "r1"})
	readMsg(t, alice, 2*time.Second) // ack joined
	readMsg(t, bob, 2*time.Second)   // ack joined
	readMsg(t, alice, 2*time.Second) // alice 收到 bob 上线 presence
	readMsg(t, bob, 2*time.Second)   // bob 收到 alice 上线 presence

	// alice 发消息 -> bob 收到
	content, _ := json.Marshal(im.ChatPayload{Content: "hello"})
	_ = alice.WriteJSON(imMessage{Type: im.TypeChat, Room: "r1", Data: content})
	ack := readMsg(t, alice, 2*time.Second)
	if ack.Type != im.TypeAck {
		t.Fatalf("expected ack, got %s", ack.Type)
	}
	msg := readMsg(t, bob, 2*time.Second)
	if msg.Type != im.TypeMessage || msg.From != "alice" {
		t.Fatalf("expected message from alice, got %+v", msg)
	}
	var md im.MessageData
	if err := json.Unmarshal(msg.Data, &md); err != nil {
		t.Fatal(err)
	}
	var payload im.ChatPayload
	if err := json.Unmarshal(md.Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Content != "hello" {
		t.Fatalf("unexpected content: %s", payload.Content)
	}

	// bob 退出房间 -> alice 收到下线 presence
	_ = bob.WriteJSON(imMessage{Type: im.TypeLeave, Room: "r1"})
	readMsg(t, bob, 2*time.Second) // ack left
	pres := readMsg(t, alice, 2*time.Second)
	if pres.Type != im.TypePresence {
		t.Fatalf("expected presence, got %s", pres.Type)
	}
	var pp im.PresencePayload
	if err := json.Unmarshal(pres.Data, &pp); err != nil {
		t.Fatal(err)
	}
	if pp.Event != "offline" || pp.UserID != "bob" {
		t.Fatalf("unexpected presence: %+v", pp)
	}
}

func TestIMHistorySync(t *testing.T) {
	_, ts := newIM(t, true)
	alice := dialIM(t, ts, "alice")
	_ = alice.WriteJSON(imMessage{Type: im.TypeJoin, Room: "h1"})
	readMsg(t, alice, 2*time.Second) // ack

	for i := 0; i < 3; i++ {
		content, _ := json.Marshal(im.ChatPayload{Content: "m"})
		_ = alice.WriteJSON(imMessage{Type: im.TypeChat, Room: "h1", Data: content})
		readMsg(t, alice, 2*time.Second) // ack sent（房间内无其他成员，无 message 广播）
	}

	// bob 加入 -> 收到 3 条历史同步
	bob := dialIM(t, ts, "bob")
	_ = bob.WriteJSON(imMessage{Type: im.TypeJoin, Room: "h1"})
	readMsg(t, bob, 2*time.Second) // ack
	syncMsg := readMsg(t, bob, 3*time.Second)
	if syncMsg.Type != im.TypeSync {
		t.Fatalf("expected sync, got %s", syncMsg.Type)
	}
	var sp im.SyncPayload
	if err := json.Unmarshal(syncMsg.Data, &sp); err != nil {
		t.Fatal(err)
	}
	if len(sp.Messages) != 3 {
		t.Fatalf("expected 3 history messages, got %d", len(sp.Messages))
	}
	if sp.Messages[0].ID >= sp.Messages[2].ID {
		t.Fatal("history should be ascending by ID")
	}
}

func TestIMChatValidation(t *testing.T) {
	_, ts := newIM(t, false)
	alice := dialIM(t, ts, "alice")
	_ = alice.WriteJSON(imMessage{Type: im.TypeChat, Room: "r", Data: []byte(`{}`)})
	m := readMsg(t, alice, 2*time.Second)
	if m.Type != im.TypeError {
		t.Fatalf("expected error for empty content, got %s", m.Type)
	}
	_ = alice.WriteJSON(imMessage{Type: im.TypeChat, Data: []byte(`{"content":"x"}`)}) // 无房间
	m = readMsg(t, alice, 2*time.Second)
	if m.Type != im.TypeError {
		t.Fatalf("expected error for missing room, got %s", m.Type)
	}
}

func TestIMCrossNodeViaBus(t *testing.T) {
	// 两个 IM 节点共享同一条 memory 总线：节点 A 上的消息应到达节点 B 的房间成员
	bus := mq.NewMemoryBus(nil)
	cfg := config.IM{Enabled: true, Path: "/im/ws", History: false}
	sa := im.NewServer(cfg, bus, testLogger())
	sb := im.NewServer(cfg, bus, testLogger())
	ctx := context.Background()
	if err := sa.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if err := sb.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sa.Stop(ctx) })
	t.Cleanup(func() { _ = sb.Stop(ctx) })

	tsA := httptest.NewServer(sa.Handler())
	defer tsA.Close()
	tsB := httptest.NewServer(sb.Handler())
	defer tsB.Close()

	alice := dialIM(t, tsA, "alice") // 节点 A
	bob := dialIM(t, tsB, "bob")     // 节点 B
	// 先确认 alice 已进房，再让 bob join，避免 presence 广播早于房间成员登记而丢失。
	_ = alice.WriteJSON(imMessage{Type: im.TypeJoin, Room: "x"})
	readMsg(t, alice, 5*time.Second)
	_ = bob.WriteJSON(imMessage{Type: im.TypeJoin, Room: "x"})
	readMsg(t, bob, 5*time.Second)
	// presence 跨节点：bob 上线应广播到 A 的 alice
	found := false
	for i := 0; i < 4; i++ {
		m := readMsg(t, alice, 5*time.Second)
		if m.Type == im.TypePresence {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("alice should receive cross-node presence")
	}

	content, _ := json.Marshal(im.ChatPayload{Content: "cross"})
	_ = alice.WriteJSON(imMessage{Type: im.TypeChat, Room: "x", Data: content})
	// bob 侧可能有滞后 presence，读到 message 为止
	var got imMessage
	msgFound := false
	for i := 0; i < 5; i++ {
		m := readMsg(t, bob, 3*time.Second)
		if m.Type == im.TypeMessage {
			got = m
			msgFound = true
			break
		}
	}
	if !msgFound {
		t.Fatal("expected cross-node message")
	}
	if got.From != "alice" {
		t.Fatalf("unexpected sender: %s", got.From)
	}
}

func TestMessageIDOrdering(t *testing.T) {
	var mu sync.Mutex
	ids := make([]string, 0, 100)
	for i := 0; i < 100; i++ {
		mu.Lock()
		ids = append(ids, im.NewMessageID())
		mu.Unlock()
	}
	for i := 1; i < len(ids); i++ {
		if ids[i] <= ids[i-1] {
			t.Fatalf("IDs not ascending at %d: %s vs %s", i, ids[i-1], ids[i])
		}
	}
}

func TestIMPrivateChat(t *testing.T) {
	_, ts := newIM(t, false)
	alice := dialIM(t, ts, "alice")
	bob := dialIM(t, ts, "bob")

	// 私聊无需进房：alice -> bob
	content, _ := json.Marshal(im.ChatPayload{Content: "private hi"})
	_ = alice.WriteJSON(imMessage{Type: im.TypeChat, To: "bob", Data: content})
	ack := readMsg(t, alice, 2*time.Second)
	if ack.Type != im.TypeAck {
		t.Fatalf("expected ack, got %s", ack.Type)
	}
	var ackData map[string]any
	if err := json.Unmarshal(ack.Data, &ackData); err != nil {
		t.Fatal(err)
	}
	if ackData["delivered_local"] != true {
		t.Fatalf("bob should be delivered locally: %+v", ackData)
	}

	m := readMsg(t, bob, 2*time.Second)
	if m.Type != im.TypeMessage || m.From != "alice" {
		t.Fatalf("expected private message from alice, got %+v", m)
	}

	// 不给自己发
	_ = alice.WriteJSON(imMessage{Type: im.TypeChat, To: "alice", Data: content})
	m = readMsg(t, alice, 2*time.Second)
	if m.Type != im.TypeError {
		t.Fatalf("self message should error, got %s", m.Type)
	}

	// 未知类型
	_ = alice.WriteJSON(imMessage{Type: "bogus"})
	m = readMsg(t, alice, 2*time.Second)
	if m.Type != im.TypeError {
		t.Fatalf("bogus type should error")
	}
}

func TestIMAdminRoutes(t *testing.T) {
	bus := mq.NewMemoryBus(nil)
	cfg := config.IM{Enabled: true, Path: "/im/ws"}
	srv := im.NewServer(cfg, bus, testLogger())
	ctx := context.Background()
	if err := srv.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Stop(ctx) })

	// 管理路由挂在测试路由器上
	r := httpx.NewRouter()
	srv.RegisterAdminRoutes(r, "/im/admin")
	ts := httptest.NewServer(r)
	t.Cleanup(ts.Close)

	wsTs := httptest.NewServer(srv.Handler())
	t.Cleanup(wsTs.Close)

	alice := dialIM(t, wsTs, "alice")
	bob := dialIM(t, wsTs, "bob")
	_ = alice.WriteJSON(imMessage{Type: im.TypeJoin, Room: "admin-room"})
	_ = bob.WriteJSON(imMessage{Type: im.TypeJoin, Room: "admin-room"})
	readMsg(t, alice, 2*time.Second)
	readMsg(t, bob, 2*time.Second)

	resp, err := http.Get(ts.URL + "/im/admin/rooms/admin-room/members")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var body struct {
		Code int `json:"code"`
		Data struct {
			Users []string `json:"users"`
			Conns int      `json:"conns"`
		} `json:"data"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&body)
	if len(body.Data.Users) != 2 || body.Data.Conns != 2 {
		t.Fatalf("members: %+v", body.Data)
	}

	resp2, err2 := http.Get(ts.URL + "/im/admin/online")
	if err2 != nil {
		t.Fatal(err2)
	}
	defer resp2.Body.Close()
	var body2 struct {
		Data struct {
			Conns int `json:"conns"`
		} `json:"data"`
	}
	_ = json.NewDecoder(resp2.Body).Decode(&body2)
	if body2.Data.Conns != 2 {
		t.Fatalf("online conns: %d", body2.Data.Conns)
	}
}

func TestIMPrivateOfflineSync(t *testing.T) {
	_, ts := newIM(t, true) // 启用历史落库

	// alice 连接后断开（离线）
	alice1 := dialIM(t, ts, "alice")
	_ = alice1.WriteJSON(imMessage{Type: im.TypePing})
	readMsg(t, alice1, 2*time.Second) // pong
	_ = alice1.Close()
	time.Sleep(150 * time.Millisecond)

	// bob 向离线的 alice 发私聊
	bob := dialIM(t, ts, "bob")
	_ = bob.WriteJSON(imMessage{Type: im.TypePing})
	readMsg(t, bob, 2*time.Second) // pong
	content, _ := json.Marshal(im.ChatPayload{Content: "offline msg"})
	_ = bob.WriteJSON(imMessage{Type: im.TypeChat, To: "alice", Data: content})
	ack := readMsg(t, bob, 2*time.Second)
	var ackData map[string]any
	if err := json.Unmarshal(ack.Data, &ackData); err != nil {
		t.Fatal(err)
	}
	if ackData["delivered_local"] != false {
		t.Fatalf("alice offline: delivered_local should be false: %+v", ackData)
	}

	// alice 重新连接 -> sync 帧收到离线私聊
	alice2 := dialIM(t, ts, "alice")
	m := readMsg(t, alice2, 3*time.Second)
	if m.Type != im.TypeSync {
		t.Fatalf("expected private sync on connect, got %s", m.Type)
	}
	var sp im.SyncPayload
	if err := json.Unmarshal(m.Data, &sp); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, msg := range sp.Messages {
		if msg.From == "bob" && msg.To == "alice" {
			var p im.ChatPayload
			_ = json.Unmarshal([]byte(msg.Payload), &p)
			if p.Content == "offline msg" {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("offline private message not in sync: %+v", sp.Messages)
	}
}

func newIMDebug(t *testing.T, withStore bool) (*im.Server, *httptest.Server) {
	t.Helper()
	bus := mq.NewMemoryBus(nil)
	opts := []im.Option{}
	if withStore {
		db, err := orm.Open(config.DB{
			Enabled: true, Driver: "sqlite",
			DSN:         filepath.Join(t.TempDir(), "im-debug.db"),
			AutoMigrate: true,
		}, slog.Default())
		if err != nil {
			t.Fatal(err)
		}
		if err := db.AutoMigrate(&im.StoredMessage{}).Start(context.Background()); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Stop(context.Background()) })
		opts = append(opts, im.WithStore(im.NewGORMMessageStore(db.DB)))
	}
	cfg := config.IM{Enabled: true, Path: "/im/ws", History: withStore, MaxHistoryPerRoom: 50}
	srv := im.NewServer(cfg, bus, slog.Default(), opts...)
	ctx := context.Background()
	if err := srv.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Stop(ctx) })
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return srv, ts
}
