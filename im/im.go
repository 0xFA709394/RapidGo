// Package im 基于 wsx（长连接）与 mq（跨节点广播）的即时消息服务层：
//
//   - JSON 消息协议：join / leave / chat / ack / presence / sync / error
//   - 房间模型：客户端 join 进入房间，chat 按房间广播
//   - 历史消息：MessageStore 接口（默认 GORM 实现）持久化 + 进房同步
//   - 在线状态：PresenceStore 接口（Redis / 进程内两种实现）
//   - 横向扩展：消息经 mq 总线扇出，各节点收到后投递给本地房间成员
//     （envelope 携带 nodeID，自环消息去重）
package im

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/rapidgo/rapidgo/config"
	"github.com/rapidgo/rapidgo/errorsx"
	"github.com/rapidgo/rapidgo/logx"
	"github.com/rapidgo/rapidgo/mq"
	"github.com/rapidgo/rapidgo/wsx"
)

// 消息类型常量。
const (
	TypeJoin     = "join"     // 客户端 -> 服务端：加入房间
	TypeLeave    = "leave"    // 客户端 -> 服务端：退出房间
	TypeChat     = "chat"     // 客户端 -> 服务端：发送房间消息
	TypeAck      = "ack"      // 服务端 -> 客户端：确认（joined/left/sent）
	TypeMessage  = "message"  // 服务端 -> 客户端：房间消息投递
	TypePresence = "presence" // 服务端 -> 客户端：成员上下线通知
	TypeSync     = "sync"     // 服务端 -> 客户端：进房历史同步
	TypeError    = "error"    // 服务端 -> 客户端：错误
	TypeBye      = "bye"      // 服务端 -> 客户端：服务停机通知
)

// ---- 协议载荷 ----

// ChatPayload 聊天消息载荷。
type ChatPayload struct {
	Content string `json:"content"`
	ReplyTo string `json:"reply_to,omitempty"`
}

// PresencePayload 上下线通知载荷。
type PresencePayload struct {
	UserID string `json:"user_id"`
	Event  string `json:"event"` // online | offline
	Room   string `json:"room,omitempty"`
}

// SyncPayload 历史同步载荷。
type SyncPayload struct {
	Room     string          `json:"room"`
	Messages []StoredMessage `json:"messages"`
}

// ErrorPayload 错误载荷。
type ErrorPayload struct {
	Code int    `json:"code"`
	Msg  string `json:"msg"`
}

// MessageData 投递给房间成员的消息体（chat → message）。
type MessageData struct {
	ID      string          `json:"id"`
	From    string          `json:"from"`
	Payload json.RawMessage `json:"payload"`
	Ts      int64           `json:"ts"`
}

// envelope 跨节点广播信封。
type envelope struct {
	NodeID string      `json:"node_id"`
	Room   string      `json:"room"`
	Msg    wsx.Message `json:"msg"`
}

func fanoutTopic() string { return "im.fanout" }

// ---- Server ----

// Server IM 服务组件：挂载 WebSocket 端点 + 总线订阅，实现 rapidgo.Component。
type Server struct {
	cfg      config.IM
	ws       *wsx.Server
	hub      *wsx.Hub
	bus      mq.Bus
	store    MessageStore // nil 表示不落库
	presence PresenceStore
	nodeID   string
	log      *slog.Logger

	mu     sync.Mutex
	stopFn func()
}

// Option 服务可选参数。
type Option func(*Server)

// WithStore 设置消息存储（启用历史消息）。
func WithStore(s MessageStore) Option { return func(srv *Server) { srv.store = s } }

// WithPresence 设置在线状态存储（默认进程内实现）。
func WithPresence(p PresenceStore) Option { return func(srv *Server) { srv.presence = p } }

// NewServer 创建 IM 服务。bus 用于跨节点广播，单机部署传 memory 总线即可。
func NewServer(cfg config.IM, bus mq.Bus, log *slog.Logger, opts ...Option) *Server {
	if log == nil {
		log = slog.Default()
	}
	s := &Server{
		cfg:      cfg,
		bus:      bus,
		nodeID:   uuid.NewString()[:8],
		presence: NewMemoryPresence(),
		log:      logx.Component(log, "im"),
	}
	for _, o := range opts {
		o(s)
	}
	s.ws = wsx.NewServer(log, serverHandler{s})
	s.hub = s.ws.Hub()
	return s
}

// Handler 返回 WebSocket 升级端点处理器，挂载到配置的 im.path 路由上。
func (s *Server) Handler() http.Handler { return s.ws }

// Hub 暴露连接中心（运维/扩展用）。
func (s *Server) Hub() *wsx.Hub { return s.hub }

// Name 组件名。
func (s *Server) Name() string { return "im" }

// Start 订阅总线，开始接收跨节点消息。
func (s *Server) Start(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	stop, err := s.bus.Subscribe(ctx, mq.SubscribeOptions{
		Topic:           fanoutTopic(),
		StartFromNewest: true, // 广播语义：kafka 下不设消费组，各节点从最新消息开始
	}, s.onBusMessage)
	if err != nil {
		return fmt.Errorf("im: subscribe fanout: %w", err)
	}
	s.stopFn = stop
	s.log.Info("ready", "node", s.nodeID, "history", s.cfg.History && s.store != nil)
	return nil
}

// Stop 通知客户端后断开全部连接并停止订阅。
func (s *Server) Stop(_ context.Context) error {
	s.mu.Lock()
	if s.stopFn != nil {
		s.stopFn()
		s.stopFn = nil
	}
	s.mu.Unlock()
	s.hub.BroadcastAll(mustJSON(wsx.Message{Type: TypeBye, Ts: time.Now().UnixMilli()}))
	s.ws.CloseAll()
	return nil
}

// ---- wsx.Handler 实现（经 serverHandler 适配）----

func (s *Server) onConnect(c *wsx.Conn) error {
	if c.UserID == "" {
		return errorsx.New(errorsx.CodeUnauthorized, "uid query param required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = s.presence.SetOnline(ctx, c.UserID, s.nodeID, 90*time.Second)
	s.log.Info("connected", "user", c.UserID, "conn", c.ID[:8])
	return nil
}

func (s *Server) onDisconnect(c *wsx.Conn, rooms []string) {
	for _, room := range rooms {
		s.broadcastPresence(c.UserID, room, "offline", c.ID)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = s.presence.SetOffline(ctx, c.UserID)
	s.log.Info("disconnected", "user", c.UserID, "conn", c.ID[:8])
}

func (s *Server) onMessage(c *wsx.Conn, msg wsx.Message) {
	switch msg.Type {
	case TypeJoin:
		s.handleJoin(c, msg)
	case TypeLeave:
		s.handleLeave(c, msg)
	case TypeChat:
		s.handleChat(c, msg)
	default:
		s.sendError(c, msg.Room, errorsx.New(errorsx.CodeBadRequest, "unknown type: "+msg.Type))
	}
}

// serverHandler 把 wsx.Handler 回调转发给 Server（避免暴露回调方法签名）。
type serverHandler struct{ s *Server }

func (h serverHandler) OnConnect(c *wsx.Conn) error          { return h.s.onConnect(c) }
func (h serverHandler) OnMessage(c *wsx.Conn, m wsx.Message) { h.s.onMessage(c, m) }
func (h serverHandler) OnDisconnect(c *wsx.Conn, rooms []string) {
	h.s.onDisconnect(c, rooms)
}

// ---- 协议处理 ----

func (s *Server) handleJoin(c *wsx.Conn, msg wsx.Message) {
	if msg.Room == "" {
		s.sendError(c, "", errorsx.New(errorsx.CodeBadRequest, "room required"))
		return
	}
	s.hub.JoinRoom(c, msg.Room)
	c.SendJSON(wsx.Message{Type: TypeAck, Room: msg.Room, Ts: time.Now().UnixMilli(),
		Data: mustJSON(map[string]string{"action": "joined"})})

	// 历史同步
	if s.cfg.History && s.store != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		limit := s.cfg.MaxHistoryPerRoom
		if limit <= 0 {
			limit = 50
		}
		msgs, err := s.store.Fetch(ctx, msg.Room, "", limit)
		if err != nil {
			s.log.Error("fetch history", "room", msg.Room, "err", err)
		} else if len(msgs) > 0 {
			c.SendJSON(wsx.Message{Type: TypeSync, Room: msg.Room, Ts: time.Now().UnixMilli(),
				Data: mustJSON(SyncPayload{Room: msg.Room, Messages: msgs})})
		}
	}
	s.broadcastPresence(c.UserID, msg.Room, "online", c.ID)
}

func (s *Server) handleLeave(c *wsx.Conn, msg wsx.Message) {
	if msg.Room == "" {
		s.sendError(c, "", errorsx.New(errorsx.CodeBadRequest, "room required"))
		return
	}
	s.hub.LeaveRoom(c, msg.Room)
	c.SendJSON(wsx.Message{Type: TypeAck, Room: msg.Room, Ts: time.Now().UnixMilli(),
		Data: mustJSON(map[string]string{"action": "left"})})
	s.broadcastPresence(c.UserID, msg.Room, "offline", c.ID)
}

// handleChat 房间消息：发号 → 落库 → ack 发送者 → 本地广播 + 总线扇出。
func (s *Server) handleChat(c *wsx.Conn, msg wsx.Message) {
	if msg.Room == "" {
		s.sendError(c, "", errorsx.New(errorsx.CodeBadRequest, "room required"))
		return
	}
	var payload ChatPayload
	if err := json.Unmarshal(msg.Data, &payload); err != nil || payload.Content == "" {
		s.sendError(c, msg.Room, errorsx.New(errorsx.CodeValidation, "content required"))
		return
	}

	stored := &StoredMessage{
		ID:        NewMessageID(),
		Room:      msg.Room,
		From:      c.UserID,
		Payload:   string(msg.Data),
		CreatedAt: time.Now(),
	}
	if s.cfg.History && s.store != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		if err := s.store.Save(ctx, stored); err != nil {
			cancel()
			s.log.Error("save message", "err", err)
			s.sendError(c, msg.Room, errorsx.Wrap(err, errorsx.CodeDB, "save failed"))
			return
		}
		cancel()
	}

	c.SendJSON(wsx.Message{Type: TypeAck, Room: msg.Room, Ts: time.Now().UnixMilli(),
		Data: mustJSON(map[string]string{"action": "sent", "id": stored.ID})})

	deliver := wsx.Message{
		Type: TypeMessage,
		Room: msg.Room,
		From: c.UserID,
		Ts:   time.Now().UnixMilli(),
		Data: mustJSON(MessageData{ID: stored.ID, From: c.UserID, Payload: msg.Data, Ts: stored.CreatedAt.UnixMilli()}),
	}
	// 本地广播（发送者除外，其已收到 ack）
	s.hub.BroadcastRoom(msg.Room, mustJSON(deliver), c.ID)
	// 总线扇出给其他节点
	s.publishFanout(msg.Room, deliver, c.ID)
}

// onBusMessage 总线消息：投递给本地房间成员（自环节点跳过）。
func (s *Server) onBusMessage(_ context.Context, m mq.Message) error {
	var env envelope
	if err := json.Unmarshal(m.Value, &env); err != nil {
		s.log.Error("bad fanout envelope", "err", err)
		return nil // 坏消息不重试
	}
	if env.NodeID == s.nodeID {
		return nil // 本节点已直投
	}
	s.hub.BroadcastRoom(env.Room, mustJSON(env.Msg), "")
	return nil
}

// broadcastPresence 成员上下线通知：本地广播 + 总线扇出。
func (s *Server) broadcastPresence(userID, room, event, skipConnID string) {
	if room == "" {
		return
	}
	msg := wsx.Message{
		Type: TypePresence,
		Room: room,
		Ts:   time.Now().UnixMilli(),
		Data: mustJSON(PresencePayload{UserID: userID, Event: event, Room: room}),
	}
	s.hub.BroadcastRoom(room, mustJSON(msg), skipConnID)
	s.publishFanout(room, msg, skipConnID)
}

func (s *Server) publishFanout(room string, msg wsx.Message, _ string) {
	env := mustJSON(envelope{NodeID: s.nodeID, Room: room, Msg: msg})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := s.bus.Publish(ctx, mq.Message{Topic: fanoutTopic(), Key: []byte(room), Value: env}); err != nil {
		s.log.Error("publish fanout", "room", room, "err", err)
	}
}

func (s *Server) sendError(c *wsx.Conn, room string, err error) {
	e := errorsx.From(err)
	c.SendJSON(wsx.Message{Type: TypeError, Room: room,
		Data: mustJSON(ErrorPayload{Code: e.Code, Msg: e.Msg})})
}

func mustJSON(v any) json.RawMessage {
	data, err := json.Marshal(v)
	if err != nil {
		return json.RawMessage("{}")
	}
	return data
}
