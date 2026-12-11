// Package wsx WebSocket 连接中心：连接注册、房间管理、心跳保活、
// 房间广播与定向单发。上层（如 im 包）通过 Handler 回调接管业务协议。
package wsx

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/rapidgo/rapidgo/uuid"
	"github.com/rapidgo/rapidgo/websocket"

	"github.com/rapidgo/rapidgo/logx"
)

// Message WebSocket 消息信封（JSON）。
type Message struct {
	Type string          `json:"type"`           // 消息类型，由上层协议定义
	Room string          `json:"room,omitempty"` // 目标房间
	To   string          `json:"to,omitempty"`   // 私聊目标用户（room 为空时生效）
	From string          `json:"from,omitempty"` // 发送者（服务端填充）
	Data json.RawMessage `json:"data,omitempty"` // 业务载荷
	Ts   int64           `json:"ts"`             // 服务端时间戳（毫秒）
}

// Conn 单个 WebSocket 连接。
type Conn struct {
	ID     string
	UserID string // 认证后的用户标识（上层可在 OnConnect 中覆盖）

	R *http.Request // 升级请求（token 模式下供鉴权读取 header/query）

	hub  *Hub
	ws   *websocket.Conn
	send chan []byte

	mu sync.Mutex // 保护 send 与 rooms 的关停/变更

	rooms map[string]bool
}

// Send 将消息投递到该连接的发送队列；队列满或连接已关停时静默丢弃。
// 与 Hub.Leave 通过 c.mu 互斥，保证不会向已关闭的 channel 发送。
func (c *Conn) Send(data []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.send == nil {
		return
	}
	select {
	case c.send <- data:
	default:
		// 队列满：标记关闭由后台执行，避免阻塞广播方
		c.hub.log.Warn("send buffer full, closing conn", "conn", c.ID, "user", c.UserID)
		send := c.send
		c.send = nil
		close(send)
		go c.hub.Remove(c)
	}
}

// SendJSON 序列化后投递。
func (c *Conn) SendJSON(v any) {
	data, err := json.Marshal(v)
	if err != nil {
		c.hub.log.Error("marshal ws message", "err", err)
		return
	}
	c.Send(data)
}

// Rooms 返回该连接已加入的房间。
func (c *Conn) Rooms() []string {
	c.hub.mu.Lock()
	defer c.hub.mu.Unlock()
	out := make([]string, 0, len(c.rooms))
	for r := range c.rooms {
		out = append(out, r)
	}
	return out
}

// ---- Hub ----

// Hub 连接与房间的注册中心。
type Hub struct {
	mu    sync.RWMutex
	conns map[string]*Conn            // connID -> conn
	users map[string]map[string]*Conn // userID -> connID -> conn
	rooms map[string]map[string]*Conn // room -> connID -> conn

	maxConns        int // 全局连接上限，0=不限
	maxConnsPerUser int // 单用户连接上限，0=不限
	log             *slog.Logger
}

// NewHub 创建 Hub。
func NewHub(log *slog.Logger) *Hub {
	if log == nil {
		log = slog.Default()
	}
	return &Hub{
		conns: map[string]*Conn{},
		users: map[string]map[string]*Conn{},
		rooms: map[string]map[string]*Conn{},
		log:   log,
	}
}

// Register 注册连接；超过连接上限时返回错误（调用方应拒绝连接）。
func (h *Hub) Register(c *Conn) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.maxConns > 0 && len(h.conns) >= h.maxConns {
		return fmt.Errorf("wsx: max conns reached (%d)", h.maxConns)
	}
	if c.UserID != "" && h.maxConnsPerUser > 0 && len(h.users[c.UserID]) >= h.maxConnsPerUser {
		return fmt.Errorf("wsx: max conns per user %s reached (%d)", c.UserID, h.maxConnsPerUser)
	}
	h.conns[c.ID] = c
	if c.UserID != "" {
		if h.users[c.UserID] == nil {
			h.users[c.UserID] = map[string]*Conn{}
		}
		h.users[c.UserID][c.ID] = c
	}
	return nil
}

// Leave 注销连接并退出其所在全部房间。
// 关闭发送队列（与 Send 互斥），然后清理 Hub 中的登记。
func (h *Hub) Leave(c *Conn) {
	c.mu.Lock()
	if c.send != nil {
		close(c.send)
		c.send = nil
	}
	c.mu.Unlock()

	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.conns, c.ID)
	if c.UserID != "" {
		if m := h.users[c.UserID]; m != nil {
			delete(m, c.ID)
			if len(m) == 0 {
				delete(h.users, c.UserID)
			}
		}
	}
	for room := range c.rooms {
		if m := h.rooms[room]; m != nil {
			delete(m, c.ID)
			if len(m) == 0 {
				delete(h.rooms, room)
			}
		}
	}
	c.rooms = map[string]bool{}
}

// Remove 仅清理 Hub 中的连接登记（不动发送队列），供队列满时的异步关停使用。
func (h *Hub) Remove(c *Conn) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.conns, c.ID)
	if c.UserID != "" {
		if m := h.users[c.UserID]; m != nil {
			delete(m, c.ID)
			if len(m) == 0 {
				delete(h.users, c.UserID)
			}
		}
	}
	for room := range c.rooms {
		if m := h.rooms[room]; m != nil {
			delete(m, c.ID)
			if len(m) == 0 {
				delete(h.rooms, room)
			}
		}
	}
	c.rooms = map[string]bool{}
}

// JoinRoom 将连接加入房间。
func (h *Hub) JoinRoom(c *Conn, room string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.rooms[room] == nil {
		h.rooms[room] = map[string]*Conn{}
	}
	h.rooms[room][c.ID] = c
	c.rooms[room] = true
}

// LeaveRoom 将连接移出房间。
func (h *Hub) LeaveRoom(c *Conn, room string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if m := h.rooms[room]; m != nil {
		delete(m, c.ID)
		if len(m) == 0 {
			delete(h.rooms, room)
		}
	}
	delete(c.rooms, room)
}

// RoomMembers 返回房间成员连接 ID 快照。
func (h *Hub) RoomMembers(room string) []*Conn {
	h.mu.RLock()
	defer h.mu.RUnlock()
	m := h.rooms[room]
	out := make([]*Conn, 0, len(m))
	for _, c := range m {
		out = append(out, c)
	}
	return out
}

// RoomCount 房间在线连接数。
func (h *Hub) RoomCount(room string) int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.rooms[room])
}

// RoomUsers 房间内去重后的用户 ID 列表（管理端点用）。
func (h *Hub) RoomUsers(room string) []string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	seen := map[string]bool{}
	var out []string
	for _, c := range h.rooms[room] {
		if c.UserID != "" && !seen[c.UserID] {
			seen[c.UserID] = true
			out = append(out, c.UserID)
		}
	}
	return out
}

// BroadcastRoom 向房间内所有连接广播（跳过 skipConnID，如消息发起者）。
func (h *Hub) BroadcastRoom(room string, data []byte, skipConnID string) {
	for _, c := range h.RoomMembers(room) {
		if c.ID == skipConnID {
			continue
		}
		c.Send(data)
	}
}

// BroadcastAll 向当前全部连接广播（如停机通知）。
func (h *Hub) BroadcastAll(data []byte) {
	h.mu.RLock()
	all := make([]*Conn, 0, len(h.conns))
	for _, c := range h.conns {
		all = append(all, c)
	}
	h.mu.RUnlock()
	for _, c := range all {
		c.Send(data)
	}
}

// SendToUser 向某用户的全部连接发送，返回送达的连接数（0 表示该用户不在线）。
func (h *Hub) SendToUser(userID string, data []byte) int {
	h.mu.RLock()
	ids := make([]string, 0)
	if m := h.users[userID]; m != nil {
		for id := range m {
			ids = append(ids, id)
		}
	}
	h.mu.RUnlock()
	n := 0
	for _, id := range ids {
		h.mu.RLock()
		c := h.conns[id]
		h.mu.RUnlock()
		if c != nil {
			c.Send(data)
			n++
		}
	}
	return n
}

// OnlineCount 当前连接总数。
func (h *Hub) OnlineCount() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.conns)
}

// ---- Server ----

// Handler 业务回调接口，由上层协议实现。
type Handler interface {
	// OnConnect 连接建立（尚未注册到 Hub）。返回错误将拒绝连接。
	OnConnect(c *Conn) error
	// OnMessage 收到客户端消息。
	OnMessage(c *Conn, msg Message)
	// OnDisconnect 连接断开（已从 Hub 移除）；rooms 为断开前的房间快照。
	OnDisconnect(c *Conn, rooms []string)
}

// Server WebSocket 服务：负责升级、读写泵与心跳；业务逻辑委托 Handler。
type Server struct {
	hub      *Hub
	upgrader websocket.Upgrader
	handler  Handler
	log      *slog.Logger

	pingInterval time.Duration
	pongTimeout  time.Duration
	readLimit    int64
}

// Option 服务可选参数。
type Option func(*Server)

// WithMaxConns 设置全局连接上限（0=不限）。超出时新连接被拒绝。
func WithMaxConns(n int) Option {
	return func(s *Server) { s.hub.maxConns = n }
}

// WithMaxConnsPerUser 设置单用户连接上限（0=不限）。
func WithMaxConnsPerUser(n int) Option {
	return func(s *Server) { s.hub.maxConnsPerUser = n }
}

// WithPing 设置心跳间隔与 pong 超时（默认 30s / 60s）。
// 任一参数非正时保留默认值，避免创建非法 ticker 或读截止时间。
func WithPing(interval, timeout time.Duration) Option {
	return func(s *Server) {
		if interval > 0 && timeout > 0 {
			s.pingInterval, s.pongTimeout = interval, timeout
		}
	}
}

// WithReadLimit 设置单条 WebSocket 消息的最大字节数（默认 1 MiB），非正值保留默认。
func WithReadLimit(limit int64) Option {
	return func(s *Server) {
		if limit > 0 {
			s.readLimit = limit
		}
	}
}

// WithOriginCheck 自定义 WebSocket Origin 校验；传 nil 恢复默认同源策略。
// 非浏览器客户端通常不带 Origin，默认会放行。
func WithOriginCheck(check func(*http.Request) bool) Option {
	return func(s *Server) { s.upgrader.CheckOrigin = check }
}

// WithAllowedOrigins 设置允许跨站握手的 Origin 精确白名单。
// 空 Origin 视为非浏览器客户端并放行；空白名单拒绝所有带 Origin 的握手。
func WithAllowedOrigins(origins ...string) Option {
	allowed := make(map[string]bool, len(origins))
	for _, origin := range origins {
		allowed[origin] = true
	}
	return func(s *Server) {
		s.upgrader.CheckOrigin = func(r *http.Request) bool {
			origin := r.Header.Get("Origin")
			return origin == "" || allowed[origin]
		}
	}
}

// NewServer 创建 WebSocket 服务。
func NewServer(log *slog.Logger, handler Handler, opts ...Option) *Server {
	if log == nil {
		log = slog.Default()
	}
	s := &Server{
		hub:          NewHub(log),
		handler:      handler,
		log:          logx.Component(log, "ws"),
		pingInterval: 30 * time.Second,
		pongTimeout:  60 * time.Second,
		readLimit:    1 << 20,
	}
	s.upgrader = websocket.Upgrader{
		ReadBufferSize:  4096,
		WriteBufferSize: 4096,
		// nil CheckOrigin 使用 gorilla 默认同源策略；普通 CORS 中间件不保护 WebSocket 握手。
	}
	for _, o := range opts {
		o(s)
	}
	return s
}

// Hub 暴露连接中心。
func (s *Server) Hub() *Hub { return s.hub }

// ServeHTTP 实现升级端点；可通过 Router.HandleRaw / Group.Handle 挂载。
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ws, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return // Upgrade 已写出错误响应
	}
	c := &Conn{
		ID:     uuid.NewString(),
		UserID: r.URL.Query().Get("uid"), // 默认以 query uid 标识；token 模式由上层鉴权后覆盖
		R:      r,
		hub:    s.hub,
		ws:     ws,
		send:   make(chan []byte, 256),
		rooms:  map[string]bool{},
	}
	if err := s.handler.OnConnect(c); err != nil {
		s.reject(ws, err.Error())
		return
	}
	if err := s.hub.Register(c); err != nil {
		s.log.Warn("conn rejected", "conn", c.ID, "err", err)
		s.reject(ws, "connection limit reached")
		return
	}
	go s.writePump(c, c.send) // 传入局部引用，避免与 Leave 置 nil 的字段竞态
	go s.readPump(c)
}

// reject 发送策略违规关闭帧后断开。
func (s *Server) reject(ws *websocket.Conn, reason string) {
	_ = ws.WriteControl(websocket.CloseMessage,
		websocket.FormatCloseMessage(websocket.ClosePolicyViolation, reason),
		time.Now().Add(time.Second))
	_ = ws.Close()
}

// CloseAll 停机时关闭全部连接。
func (s *Server) CloseAll() {
	s.hub.mu.Lock()
	conns := make([]*Conn, 0, len(s.hub.conns))
	for _, c := range s.hub.conns {
		conns = append(conns, c)
	}
	s.hub.mu.Unlock()
	for _, c := range conns {
		_ = c.ws.Close()
		s.hub.Leave(c)
	}
}

// readPump 读循环：pong 保活 + 消息分发。
func (s *Server) readPump(c *Conn) {
	defer func() {
		rooms := c.Rooms() // Leave 前取快照，供业务回调使用
		_ = c.ws.Close()
		s.hub.Leave(c)
		s.handler.OnDisconnect(c, rooms)
	}()
	c.ws.SetReadLimit(s.readLimit)
	_ = c.ws.SetReadDeadline(time.Now().Add(s.pongTimeout))
	c.ws.SetPongHandler(func(string) error {
		return c.ws.SetReadDeadline(time.Now().Add(s.pongTimeout))
	})
	for {
		var msg Message
		if err := c.ws.ReadJSON(&msg); err != nil {
			if websocket.IsUnexpectedCloseError(err,
				websocket.CloseGoingAway, websocket.CloseNormalClosure, websocket.CloseNoStatusReceived) {
				s.log.Warn("ws read error", "conn", c.ID, "err", err)
			}
			return
		}
		if msg.From == "" {
			msg.From = c.UserID
		}
		msg.Ts = time.Now().UnixMilli()
		s.handler.OnMessage(c, msg)
	}
}

// writePump 写循环：心跳 ping + 发送队列。
// send 为启动时捕获的队列引用（Hub.Leave 会关闭该 channel 并置空字段）。
func (s *Server) writePump(c *Conn, send chan []byte) {
	ticker := time.NewTicker(s.pingInterval)
	defer func() {
		ticker.Stop()
		_ = c.ws.Close()
	}()
	for {
		select {
		case data, ok := <-send:
			_ = c.ws.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if !ok {
				_ = c.ws.WriteMessage(websocket.CloseMessage, []byte{})
				return
			}
			if err := c.ws.WriteMessage(websocket.TextMessage, data); err != nil {
				return
			}
		case <-ticker.C:
			_ = c.ws.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if err := c.ws.WriteMessage(websocket.PingMessage, nil); err != nil {
				return
			}
		}
	}
}
