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
	"strings"
	"sync"
	"time"

	"github.com/rapidgo/rapidgo/ratelimit"
	"github.com/rapidgo/rapidgo/uuid"

	"github.com/rapidgo/rapidgo/config"
	"github.com/rapidgo/rapidgo/errorsx"
	"github.com/rapidgo/rapidgo/logx"
	"github.com/rapidgo/rapidgo/metrics"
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
	TypePing     = "ping"     // 客户端 -> 服务端：应用层心跳（presence 续期）
	TypePong     = "pong"     // 服务端 -> 客户端：心跳应答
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

// Authenticator 连接鉴权器：token -> 用户 ID。
// 生产环境必须实现并通过 WithAuthenticator 注入（如复用 JWT 中间件的密钥）。
type Authenticator interface {
	Authenticate(ctx context.Context, token string) (userID string, err error)
}

// AuthenticatorFunc 函数式鉴权器适配。
type AuthenticatorFunc func(ctx context.Context, token string) (userID string, err error)

// Authenticate 实现 Authenticator 接口。
func (f AuthenticatorFunc) Authenticate(ctx context.Context, token string) (string, error) {
	return f(ctx, token)
}

// ---- Server ----

// Server IM 服务组件：挂载 WebSocket 端点 + 总线订阅，实现 rapidgo.Component。
type Server struct {
	cfg      config.IM
	ws       *wsx.Server
	hub      *wsx.Hub
	bus      mq.Bus
	store    MessageStore // nil 表示不落库
	presence PresenceStore
	auth     Authenticator // nil 且 auth_mode=query 时使用 query uid（仅限开发）
	nodeID   string
	log      *slog.Logger
	metrics  *metrics.Metrics

	limiterMu sync.Mutex
	limiter   map[string]*ratelimit.Limiter // 用户上行限流

	connOpts []wsx.Option

	mu     sync.Mutex
	stopFn func()
}

// Option 服务可选参数。
type Option func(*Server)

// WithStore 设置消息存储（启用历史消息）。
func WithStore(s MessageStore) Option { return func(srv *Server) { srv.store = s } }

// WithPresence 设置在线状态存储（默认进程内实现）。
func WithPresence(p PresenceStore) Option { return func(srv *Server) { srv.presence = p } }

// WithAuthenticator 设置连接鉴权器（token 模式必需）。
func WithAuthenticator(a Authenticator) Option { return func(srv *Server) { srv.auth = a } }

// WithMetrics 注入指标集合，上报 WebSocket 在线连接数。
func WithMetrics(m *metrics.Metrics) Option { return func(srv *Server) { srv.metrics = m } }

// WithMaxConns 设置全局连接上限（透传 wsx）。
func WithMaxConns(n int) Option {
	return func(srv *Server) { srv.connOpts = append(srv.connOpts, wsx.WithMaxConns(n)) }
}

// WithMaxConnsPerUser 设置单用户连接上限（透传 wsx）。
func WithMaxConnsPerUser(n int) Option {
	return func(srv *Server) { srv.connOpts = append(srv.connOpts, wsx.WithMaxConnsPerUser(n)) }
}

// WithReadLimit 设置单条 WebSocket 消息的最大字节数（透传 wsx）。
func WithReadLimit(limit int64) Option {
	return func(srv *Server) { srv.connOpts = append(srv.connOpts, wsx.WithReadLimit(limit)) }
}

// WithAllowedOrigins 设置允许跨站握手的 Origin 白名单（透传 wsx）。
func WithAllowedOrigins(origins ...string) Option {
	return func(srv *Server) { srv.connOpts = append(srv.connOpts, wsx.WithAllowedOrigins(origins...)) }
}

// WithOriginCheck 自定义 WebSocket Origin 校验（透传 wsx），nil 恢复同源默认策略。
func WithOriginCheck(check func(*http.Request) bool) Option {
	return func(srv *Server) { srv.connOpts = append(srv.connOpts, wsx.WithOriginCheck(check)) }
}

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
		limiter:  map[string]*ratelimit.Limiter{},
		log:      logx.Component(log, "im"),
	}
	for _, o := range opts {
		o(s)
	}
	s.ws = wsx.NewServer(log, serverHandler{s}, s.connOpts...)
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

// presenceTTL 在线状态 TTL；客户端需周期性 ping 续期。
const presenceTTL = 90 * time.Second

// ---- wsx.Handler 实现（经 serverHandler 适配）----

func (s *Server) onConnect(c *wsx.Conn) error {
	// token 模式：从 query token 或 Authorization 头取 token 鉴权，
	// 鉴权结果覆盖 c.UserID（防伪造身份）。
	if s.cfg.AuthMode == "token" {
		if s.auth == nil {
			return errorsx.New(errorsx.CodeInternal, "auth_mode=token 但未配置鉴权器")
		}
		token := c.R.URL.Query().Get("token")
		if token == "" {
			if h := c.R.Header.Get("Authorization"); strings.HasPrefix(h, "Bearer ") {
				token = strings.TrimPrefix(h, "Bearer ")
			}
		}
		if token == "" {
			return errorsx.New(errorsx.CodeUnauthorized, "token required")
		}
		actx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		uid, err := s.auth.Authenticate(actx, token)
		if err != nil {
			return errorsx.Wrap(err, errorsx.CodeUnauthorized, "authentication failed")
		}
		if uid == "" {
			return errorsx.New(errorsx.CodeUnauthorized, "authentication failed")
		}
		c.UserID = uid
	} else if c.UserID == "" {
		// query 模式（开发/单机）：缺省取 query uid
		return errorsx.New(errorsx.CodeUnauthorized, "uid query param required")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = s.presence.SetOnline(ctx, c.UserID, s.nodeID, presenceTTL)

	// 私聊离线同步：拉取与该用户相关的最近私聊消息
	if s.cfg.History && s.store != nil {
		sctx, scancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer scancel()
		limit := s.cfg.MaxHistoryPerRoom
		if limit <= 0 {
			limit = 50
		}
		if msgs, err := s.store.FetchPrivate(sctx, c.UserID, limit); err != nil {
			s.log.Error("fetch private history", "user", c.UserID, "err", err)
		} else if len(msgs) > 0 {
			c.SendJSON(wsx.Message{Type: TypeSync, Ts: time.Now().UnixMilli(),
				Data: mustJSON(SyncPayload{Room: "", Messages: msgs})})
		}
	}

	if s.metrics != nil {
		s.metrics.SetWSConns(s.hub.OnlineCount())
	}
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
	if s.metrics != nil {
		s.metrics.SetWSConns(s.hub.OnlineCount())
	}
	s.log.Info("disconnected", "user", c.UserID, "conn", c.ID[:8])
}

func (s *Server) onMessage(c *wsx.Conn, msg wsx.Message) {
	switch msg.Type {
	case TypePing:
		// 应用层心跳：pong 应答 + presence 续期
		c.SendJSON(wsx.Message{Type: TypePong, Ts: time.Now().UnixMilli()})
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = s.presence.SetOnline(ctx, c.UserID, s.nodeID, presenceTTL)
		return
	case TypeJoin:
		s.handleJoin(c, msg)
	case TypeLeave:
		s.handleLeave(c, msg)
	case TypeChat:
		if !s.allowMessage(c.UserID) {
			s.sendError(c, msg.Room, errorsx.New(errorsx.CodeTooManyRequests, "message rate limit exceeded"))
			return
		}
		s.handleChat(c, msg)
	default:
		s.sendError(c, msg.Room, errorsx.New(errorsx.CodeBadRequest, "unknown type: "+msg.Type))
	}
}

// allowMessage 用户级上行限流（令牌桶，突发为速率的 2 倍）。
func (s *Server) allowMessage(userID string) bool {
	if s.cfg.MsgRate <= 0 {
		return true
	}
	s.limiterMu.Lock()
	defer s.limiterMu.Unlock()
	lim, ok := s.limiter[userID]
	if !ok {
		lim = ratelimit.NewLimiter(ratelimit.Limit(s.cfg.MsgRate), 2*s.cfg.MsgRate)
		s.limiter[userID] = lim
	}
	return lim.Allow()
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
	if s.cfg.MaxRoomMembers > 0 && s.hub.RoomCount(msg.Room) >= s.cfg.MaxRoomMembers {
		s.sendError(c, msg.Room, errorsx.New(errorsx.CodeTooManyRequests, "room is full"))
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

// handleChat 消息发送：To 非空走私聊（直投 + 总线定向扇出），
// 否则为房间消息（落库 → ack 发送者 → 本地广播 + 总线扇出）。
func (s *Server) handleChat(c *wsx.Conn, msg wsx.Message) {
	var payload ChatPayload
	if err := json.Unmarshal(msg.Data, &payload); err != nil || payload.Content == "" {
		s.sendError(c, msg.Room, errorsx.New(errorsx.CodeValidation, "content required"))
		return
	}

	if msg.To != "" {
		s.handlePrivateChat(c, msg)
		return
	}

	if msg.Room == "" {
		s.sendError(c, "", errorsx.New(errorsx.CodeBadRequest, "room or to required"))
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

// privateRoom 合成私聊房间名：按字典序拼接双方（去重查询用）。
func privateRoom(a, b string) string {
	if a > b {
		a, b = b, a
	}
	return "p:" + a + ":" + b
}

// handlePrivateChat 私聊：落库（合成房间）→ 直投目标用户（本地 SendToUser +
// 总线定向扇出）。接收方离线时 ack 返回 delivered_local=false，消息保留在
// 私聊历史中，接收者下次连接时通过 sync 帧拉取。
func (s *Server) handlePrivateChat(c *wsx.Conn, msg wsx.Message) {
	if msg.To == c.UserID {
		s.sendError(c, "", errorsx.New(errorsx.CodeBadRequest, "cannot message yourself"))
		return
	}
	id := NewMessageID()
	deliver := wsx.Message{
		Type: TypeMessage,
		To:   msg.To,
		From: c.UserID,
		Ts:   time.Now().UnixMilli(),
		Data: mustJSON(MessageData{ID: id, From: c.UserID, Payload: msg.Data, Ts: time.Now().UnixMilli()}),
	}

	// 私聊历史（离线可拉取）
	if s.cfg.History && s.store != nil {
		stored := &StoredMessage{
			ID:        id,
			Room:      privateRoom(c.UserID, msg.To),
			From:      c.UserID,
			To:        msg.To,
			Payload:   string(msg.Data),
			CreatedAt: time.Now(),
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		if err := s.store.Save(ctx, stored); err != nil {
			cancel()
			s.log.Error("save private message", "err", err)
			s.sendError(c, "", errorsx.Wrap(err, errorsx.CodeDB, "save failed"))
			return
		}
		cancel()
	}

	deliveredLocal := s.hub.SendToUser(msg.To, mustJSON(deliver)) > 0

	env := mustJSON(envelope{NodeID: s.nodeID, Room: "", Msg: deliver})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := s.bus.Publish(ctx, mq.Message{Topic: fanoutTopic(), Key: []byte(msg.To), Value: env}); err != nil {
		s.log.Error("publish private fanout", "err", err)
	}

	ctx2, cancel2 := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel2()
	online, _ := s.presence.IsOnline(ctx2, msg.To)

	c.SendJSON(wsx.Message{Type: TypeAck, Room: "", Ts: time.Now().UnixMilli(),
		Data: mustJSON(map[string]any{
			"action":           "sent",
			"id":               id,
			"to":               msg.To,
			"delivered_local":  deliveredLocal,
			"recipient_online": online,
		})})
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
	if env.Msg.To != "" {
		// 私聊：各节点尝试投递本地该用户（只有持有者连接的节点真正送达）
		s.hub.SendToUser(env.Msg.To, mustJSON(env.Msg))
		return nil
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
