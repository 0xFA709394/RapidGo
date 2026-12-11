// Package websocket 是框架内置的 RFC 6455 WebSocket 实现（服务端升级 + 客户端拨号），
// 支持文本/二进制帧、分片、ping/pong、关闭帧、掩码、读限制、Origin 校验与并发写保护。
package websocket

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"crypto/sha1"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// 帧类型。
const (
	TextMessage   = 1
	BinaryMessage = 2
	CloseMessage  = 8
	PingMessage   = 9
	PongMessage   = 10
)

// 关闭码。
const (
	CloseNormalClosure     = 1000
	CloseGoingAway         = 1001
	CloseProtocolError     = 1002
	CloseUnsupportedData   = 1003
	CloseNoStatusReceived  = 1005
	CloseAbnormalClosure   = 1006
	CloseInvalidPayload    = 1007
	ClosePolicyViolation   = 1008
	CloseMessageTooBig     = 1009
	CloseInternalServerErr = 1011
)

const websocketGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

// CloseError 表示收到对端关闭帧或异常关闭。
type CloseError struct {
	Code int
	Text string
}

func (e *CloseError) Error() string {
	if e.Text == "" {
		return fmt.Sprintf("websocket: close %d", e.Code)
	}
	return fmt.Sprintf("websocket: close %d: %s", e.Code, e.Text)
}

// IsUnexpectedCloseError 判断关闭错误是否不在允许列表中。
func IsUnexpectedCloseError(err error, expected ...int) bool {
	var closeErr *CloseError
	if !errors.As(err, &closeErr) {
		return false
	}
	for _, code := range expected {
		if closeErr.Code == code {
			return false
		}
	}
	return true
}

// FormatCloseMessage 构造关闭帧载荷。
func FormatCloseMessage(code int, text string) []byte {
	if code == 0 {
		return nil
	}
	payload := make([]byte, 2+len(text))
	binary.BigEndian.PutUint16(payload, uint16(code))
	copy(payload[2:], text)
	if len(payload) > 125 {
		payload = payload[:125]
	}
	return payload
}

// Conn 是 WebSocket 连接。
type Conn struct {
	conn   net.Conn
	reader *bufio.Reader
	writer *bufio.Writer
	server bool

	writeMu     sync.Mutex
	readLimit   int64
	pongHandler func(string) error
	closed      bool
}

// Upgrader 将 HTTP 请求升级为 WebSocket。
type Upgrader struct {
	ReadBufferSize  int
	WriteBufferSize int
	CheckOrigin     func(*http.Request) bool
}

// Upgrade 执行握手并返回连接。
func (u *Upgrader) Upgrade(w http.ResponseWriter, r *http.Request, responseHeader http.Header) (*Conn, error) {
	if r.Method != http.MethodGet || !headerContains(r.Header, "Connection", "upgrade") || !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		http.Error(w, "bad websocket handshake", http.StatusBadRequest)
		return nil, errors.New("websocket: bad handshake")
	}
	if r.Header.Get("Sec-WebSocket-Version") != "13" {
		w.Header().Set("Sec-WebSocket-Version", "13")
		http.Error(w, "unsupported websocket version", http.StatusUpgradeRequired)
		return nil, errors.New("websocket: unsupported version")
	}
	key := r.Header.Get("Sec-WebSocket-Key")
	if decoded, err := base64.StdEncoding.DecodeString(key); err != nil || len(decoded) != 16 {
		http.Error(w, "bad websocket key", http.StatusBadRequest)
		return nil, errors.New("websocket: bad key")
	}
	check := u.CheckOrigin
	if check == nil {
		check = checkSameOrigin
	}
	if !check(r) {
		http.Error(w, "websocket origin not allowed", http.StatusForbidden)
		return nil, errors.New("websocket: origin not allowed")
	}
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "websocket not supported", http.StatusInternalServerError)
		return nil, errors.New("websocket: hijack unsupported")
	}
	netConn, rw, err := hijacker.Hijack()
	if err != nil {
		return nil, fmt.Errorf("websocket: hijack: %w", err)
	}
	if u.ReadBufferSize > 0 && rw.Reader.Buffered() == 0 {
		rw.Reader = bufio.NewReaderSize(netConn, u.ReadBufferSize)
	}
	if u.WriteBufferSize > 0 {
		rw.Writer = bufio.NewWriterSize(netConn, u.WriteBufferSize)
	}
	accept := acceptKey(key)
	fmt.Fprintf(rw.Writer, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n", accept)
	for name, values := range responseHeader {
		for _, value := range values {
			fmt.Fprintf(rw.Writer, "%s: %s\r\n", name, value)
		}
	}
	fmt.Fprint(rw.Writer, "\r\n")
	if err := rw.Writer.Flush(); err != nil {
		_ = netConn.Close()
		return nil, fmt.Errorf("websocket: write handshake: %w", err)
	}
	return &Conn{conn: netConn, reader: rw.Reader, writer: rw.Writer, server: true, readLimit: 1 << 20}, nil
}

func acceptKey(key string) string {
	sum := sha1.Sum([]byte(key + websocketGUID))
	return base64.StdEncoding.EncodeToString(sum[:])
}

func checkSameOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	parsed, err := url.Parse(origin)
	if err != nil {
		return false
	}
	return strings.EqualFold(parsed.Host, r.Host)
}

func headerContains(header http.Header, key, token string) bool {
	for _, value := range header.Values(key) {
		for _, part := range strings.Split(value, ",") {
			if strings.EqualFold(strings.TrimSpace(part), token) {
				return true
			}
		}
	}
	return false
}

// Dialer 配置客户端拨号。
type Dialer struct {
	NetDial          func(network, addr string) (net.Conn, error)
	TLSClientConfig  *tls.Config
	HandshakeTimeout time.Duration
	ReadBufferSize   int
	WriteBufferSize  int
}

// DefaultDialer 是默认客户端拨号器。
var DefaultDialer = &Dialer{}

// Dial 使用默认拨号器连接。
func Dial(urlStr string, requestHeader http.Header) (*Conn, *http.Response, error) {
	return DefaultDialer.Dial(urlStr, requestHeader)
}

// Dial 连接 ws/wss 服务并完成握手。
func (d *Dialer) Dial(urlStr string, requestHeader http.Header) (*Conn, *http.Response, error) {
	parsed, err := url.Parse(urlStr)
	if err != nil || (parsed.Scheme != "ws" && parsed.Scheme != "wss") {
		return nil, nil, fmt.Errorf("websocket: invalid url %q", urlStr)
	}
	host := parsed.Host
	address := host
	if !strings.Contains(address, ":") {
		if parsed.Scheme == "wss" {
			address += ":443"
		} else {
			address += ":80"
		}
	}
	dial := d.NetDial
	if dial == nil {
		dial = (&net.Dialer{Timeout: 10 * time.Second}).Dial
	}
	netConn, err := dial("tcp", address)
	if err != nil {
		return nil, nil, fmt.Errorf("websocket: dial: %w", err)
	}
	if parsed.Scheme == "wss" {
		tlsConfig := d.TLSClientConfig
		if tlsConfig == nil {
			tlsConfig = &tls.Config{ServerName: parsed.Hostname()}
		}
		tlsConn := tls.Client(netConn, tlsConfig)
		if err := tlsConn.Handshake(); err != nil {
			_ = netConn.Close()
			return nil, nil, fmt.Errorf("websocket: tls handshake: %w", err)
		}
		netConn = tlsConn
	}
	timeout := d.HandshakeTimeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	_ = netConn.SetDeadline(time.Now().Add(timeout))
	keyBytes := make([]byte, 16)
	if _, err := rand.Read(keyBytes); err != nil {
		_ = netConn.Close()
		return nil, nil, err
	}
	key := base64.StdEncoding.EncodeToString(keyBytes)
	path := parsed.RequestURI()
	if path == "" {
		path = "/"
	}
	var request bytes.Buffer
	fmt.Fprintf(&request, "GET %s HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\n", path, host, key)
	for name, values := range requestHeader {
		for _, value := range values {
			fmt.Fprintf(&request, "%s: %s\r\n", name, value)
		}
	}
	fmt.Fprint(&request, "\r\n")
	writer := bufio.NewWriter(netConn)
	if _, err := writer.Write(request.Bytes()); err != nil {
		_ = netConn.Close()
		return nil, nil, err
	}
	if err := writer.Flush(); err != nil {
		_ = netConn.Close()
		return nil, nil, err
	}
	readerSize := d.ReadBufferSize
	if readerSize <= 0 {
		readerSize = 4096
	}
	reader := bufio.NewReaderSize(netConn, readerSize)
	req := &http.Request{Method: http.MethodGet, URL: parsed, Host: host}
	resp, err := http.ReadResponse(reader, req)
	if err != nil {
		_ = netConn.Close()
		return nil, nil, err
	}
	if resp.StatusCode != http.StatusSwitchingProtocols || !strings.EqualFold(resp.Header.Get("Upgrade"), "websocket") ||
		resp.Header.Get("Sec-WebSocket-Accept") != acceptKey(key) {
		_ = resp.Body.Close()
		_ = netConn.Close()
		return nil, resp, errors.New("websocket: bad server handshake")
	}
	_ = netConn.SetDeadline(time.Time{})
	writerSize := d.WriteBufferSize
	if writerSize <= 0 {
		writerSize = 4096
	}
	return &Conn{conn: netConn, reader: reader, writer: bufio.NewWriterSize(netConn, writerSize), server: false, readLimit: 1 << 20}, resp, nil
}

// SetReadLimit 设置单条消息最大字节数。
func (c *Conn) SetReadLimit(limit int64) {
	if limit > 0 {
		c.readLimit = limit
	}
}

// SetReadDeadline 设置读截止时间。
func (c *Conn) SetReadDeadline(t time.Time) error { return c.conn.SetReadDeadline(t) }

// SetWriteDeadline 设置写截止时间。
func (c *Conn) SetWriteDeadline(t time.Time) error { return c.conn.SetWriteDeadline(t) }

// SetPongHandler 设置 pong 回调。
func (c *Conn) SetPongHandler(handler func(string) error) { c.pongHandler = handler }

// Close 关闭底层连接。
func (c *Conn) Close() error {
	c.writeMu.Lock()
	if c.closed {
		c.writeMu.Unlock()
		return nil
	}
	c.closed = true
	c.writeMu.Unlock()
	return c.conn.Close()
}

// WriteJSON 发送 JSON 文本消息。
func (c *Conn) WriteJSON(v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return c.WriteMessage(TextMessage, data)
}

// ReadJSON 读取一条 JSON 消息。
func (c *Conn) ReadJSON(v any) error {
	_, data, err := c.ReadMessage()
	if err != nil {
		return err
	}
	return json.Unmarshal(data, v)
}

// WriteMessage 发送文本/二进制/控制消息。
func (c *Conn) WriteMessage(messageType int, data []byte) error {
	switch messageType {
	case TextMessage, BinaryMessage:
		return c.writeFrame(true, byte(messageType), data)
	case CloseMessage, PingMessage, PongMessage:
		if len(data) > 125 {
			return errors.New("websocket: control payload too large")
		}
		return c.writeFrame(true, byte(messageType), data)
	default:
		return errors.New("websocket: unsupported message type")
	}
}

// WriteControl 在指定截止时间前发送控制帧。
func (c *Conn) WriteControl(messageType int, data []byte, deadline time.Time) error {
	if len(data) > 125 {
		return errors.New("websocket: control payload too large")
	}
	if !deadline.IsZero() {
		_ = c.conn.SetWriteDeadline(deadline)
	}
	return c.WriteMessage(messageType, data)
}

// ReadMessage 读取一条完整消息，自动处理 ping/pong/关闭帧与分片。
func (c *Conn) ReadMessage() (int, []byte, error) {
	var messageType int
	var payload []byte
	fragmented := false
	for {
		fin, opcode, data, err := c.readFrame()
		if err != nil {
			return 0, nil, err
		}
		switch opcode {
		case PingMessage:
			_ = c.WriteControl(PongMessage, data, time.Now().Add(5*time.Second))
			continue
		case PongMessage:
			if c.pongHandler != nil {
				if err := c.pongHandler(string(data)); err != nil {
					return 0, nil, err
				}
			}
			continue
		case CloseMessage:
			code := CloseNoStatusReceived
			text := ""
			response := []byte{}
			if len(data) >= 2 {
				code = int(binary.BigEndian.Uint16(data[:2]))
				text = string(data[2:])
				response = FormatCloseMessage(code, "")
			}
			_ = c.WriteControl(CloseMessage, response, time.Now().Add(time.Second))
			return 0, nil, &CloseError{Code: code, Text: text}
		case TextMessage, BinaryMessage:
			if fragmented {
				return 0, nil, errors.New("websocket: unexpected data frame during fragmentation")
			}
			messageType = int(opcode)
			payload = data
			fragmented = !fin
		case 0: // continuation
			if !fragmented {
				return 0, nil, errors.New("websocket: unexpected continuation frame")
			}
			payload = append(payload, data...)
			if int64(len(payload)) > c.readLimit {
				return 0, nil, errors.New("websocket: message exceeds read limit")
			}
			fragmented = !fin
		default:
			return 0, nil, fmt.Errorf("websocket: unsupported opcode %d", opcode)
		}
		if !fragmented {
			return messageType, payload, nil
		}
	}
}

func (c *Conn) readFrame() (bool, byte, []byte, error) {
	var header [2]byte
	if _, err := io.ReadFull(c.reader, header[:]); err != nil {
		return false, 0, nil, err
	}
	fin := header[0]&0x80 != 0
	if header[0]&0x70 != 0 {
		return false, 0, nil, errors.New("websocket: reserved bits set")
	}
	opcode := header[0] & 0x0f
	masked := header[1]&0x80 != 0
	if c.server && !masked {
		return false, 0, nil, errors.New("websocket: client frame must be masked")
	}
	if !c.server && masked {
		return false, 0, nil, errors.New("websocket: server frame must not be masked")
	}
	length := int64(header[1] & 0x7f)
	switch length {
	case 126:
		var ext [2]byte
		if _, err := io.ReadFull(c.reader, ext[:]); err != nil {
			return false, 0, nil, err
		}
		length = int64(binary.BigEndian.Uint16(ext[:]))
	case 127:
		var ext [8]byte
		if _, err := io.ReadFull(c.reader, ext[:]); err != nil {
			return false, 0, nil, err
		}
		value := binary.BigEndian.Uint64(ext[:])
		if value > 1<<63-1 {
			return false, 0, nil, errors.New("websocket: invalid payload length")
		}
		length = int64(value)
	}
	if opcode >= 8 {
		if !fin {
			return false, 0, nil, errors.New("websocket: fragmented control frame")
		}
		if length > 125 {
			return false, 0, nil, errors.New("websocket: control frame too large")
		}
	}
	if length > c.readLimit {
		return false, 0, nil, errors.New("websocket: message exceeds read limit")
	}
	var mask [4]byte
	if masked {
		if _, err := io.ReadFull(c.reader, mask[:]); err != nil {
			return false, 0, nil, err
		}
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(c.reader, payload); err != nil {
		return false, 0, nil, err
	}
	if masked {
		for i := range payload {
			payload[i] ^= mask[i%4]
		}
	}
	return fin, opcode, payload, nil
}

func (c *Conn) writeFrame(fin bool, opcode byte, payload []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.closed {
		return errors.New("websocket: connection closed")
	}
	first := opcode
	if fin {
		first |= 0x80
	}
	header := []byte{first}
	maskBit := byte(0)
	if !c.server {
		maskBit = 0x80
	}
	length := len(payload)
	switch {
	case length < 126:
		header = append(header, maskBit|byte(length))
	case length <= 65535:
		header = append(header, maskBit|126, byte(length>>8), byte(length))
	default:
		header = append(header, maskBit|127)
		var ext [8]byte
		binary.BigEndian.PutUint64(ext[:], uint64(length))
		header = append(header, ext[:]...)
	}
	var mask [4]byte
	if !c.server {
		if _, err := rand.Read(mask[:]); err != nil {
			return err
		}
		header = append(header, mask[:]...)
	}
	if _, err := c.writer.Write(header); err != nil {
		return err
	}
	if !c.server {
		masked := make([]byte, len(payload))
		for i := range payload {
			masked[i] = payload[i] ^ mask[i%4]
		}
		payload = masked
	}
	if _, err := c.writer.Write(payload); err != nil {
		return err
	}
	return c.writer.Flush()
}
