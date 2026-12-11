// Package redisx 是框架内置的轻量 RESP2 Redis 客户端，用于逐步替换 go-redis。
// 当前覆盖 GET/SET/SETNX/DEL/INCR/EXPIRE/EXISTS/GETDEL/PING/EVAL 等基础命令。
package redisx

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Nil 表示 key 不存在。
var Nil = errors.New("redisx: nil")

// Options 配置客户端。
type Options struct {
	Addr         string
	Password     string
	DB           int
	DialTimeout  time.Duration
	ReadTimeout  time.Duration
	WriteTimeout time.Duration
	PoolSize     int
}

// Client 是并发安全的 Redis 客户端。
type Client struct {
	opts Options
	mu   sync.Mutex
	pool chan *connection
}

type connection struct {
	conn net.Conn
	rw   *bufio.ReadWriter
}

// NewClient 创建客户端（首次命令时建立连接）。
func NewClient(opts Options) *Client {
	if opts.Addr == "" {
		opts.Addr = "127.0.0.1:6379"
	}
	if opts.DialTimeout <= 0 {
		opts.DialTimeout = 5 * time.Second
	}
	if opts.ReadTimeout <= 0 {
		opts.ReadTimeout = 5 * time.Second
	}
	if opts.WriteTimeout <= 0 {
		opts.WriteTimeout = 5 * time.Second
	}
	if opts.PoolSize <= 0 {
		opts.PoolSize = 10
	}
	return &Client{opts: opts, pool: make(chan *connection, opts.PoolSize)}
}

// Close 关闭全部连接。
func (c *Client) Close() error {
	if c == nil {
		return nil
	}
	for {
		select {
		case conn := <-c.pool:
			_ = conn.conn.Close()
		default:
			return nil
		}
	}
}

// Ping 探活。
func (c *Client) Ping(ctx context.Context) *StatusCmd {
	return &StatusCmd{cmd: c.do(ctx, "PING")}
}

// Get 读取字符串。
func (c *Client) Get(ctx context.Context, key string) *StringCmd {
	return &StringCmd{cmd: c.do(ctx, "GET", key)}
}

// Set 写入字符串，ttl<=0 不过期。
func (c *Client) Set(ctx context.Context, key string, value any, ttl time.Duration) *StatusCmd {
	args := []any{"SET", key, value}
	if ttl > 0 {
		args = append(args, "PX", ttl.Milliseconds())
	}
	return &StatusCmd{cmd: c.do(ctx, args...)}
}

// SetNX 仅当 key 不存在时写入。
func (c *Client) SetNX(ctx context.Context, key string, value any, ttl time.Duration) *BoolCmd {
	args := []any{"SET", key, value, "NX"}
	if ttl > 0 {
		args = append(args, "PX", ttl.Milliseconds())
	}
	return &BoolCmd{cmd: c.do(ctx, args...)}
}

// Del 删除 keys。
func (c *Client) Del(ctx context.Context, keys ...string) *IntCmd {
	args := []any{"DEL"}
	for _, key := range keys {
		args = append(args, key)
	}
	return &IntCmd{cmd: c.do(ctx, args...)}
}

// Incr 原子自增。
func (c *Client) Incr(ctx context.Context, key string) *IntCmd {
	return &IntCmd{cmd: c.do(ctx, "INCR", key)}
}

// Expire 设置过期。
func (c *Client) Expire(ctx context.Context, key string, ttl time.Duration) *BoolCmd {
	return &BoolCmd{cmd: c.do(ctx, "EXPIRE", key, int64(ttl.Seconds()))}
}

// Exists 判断 key 数量。
func (c *Client) Exists(ctx context.Context, keys ...string) *IntCmd {
	args := []any{"EXISTS"}
	for _, key := range keys {
		args = append(args, key)
	}
	return &IntCmd{cmd: c.do(ctx, args...)}
}

// PTTL 返回 key 剩余毫秒；-1 表示无过期，-2 表示不存在。
func (c *Client) PTTL(ctx context.Context, key string) *DurationCmd {
	return &DurationCmd{cmd: c.do(ctx, "PTTL", key)}
}

// Addr 返回配置地址。
func (c *Client) Addr() string {
	if c == nil {
		return ""
	}
	return c.opts.Addr
}

// GetDel 读取并删除。
func (c *Client) GetDel(ctx context.Context, key string) *StringCmd {
	return &StringCmd{cmd: c.do(ctx, "GETDEL", key)}
}

// Eval 执行 Lua 脚本。
func (c *Client) Eval(ctx context.Context, script string, keys []string, args ...any) *Cmd {
	call := []any{"EVAL", script, len(keys)}
	for _, key := range keys {
		call = append(call, key)
	}
	call = append(call, args...)
	return &Cmd{cmd: c.do(ctx, call...)}
}

// Scan 使用 SCAN 遍历 key。
func (c *Client) Scan(ctx context.Context, cursor uint64, match string, count int64) *ScanCmd {
	args := []any{"SCAN", strconv.FormatUint(cursor, 10)}
	if match != "" {
		args = append(args, "MATCH", match)
	}
	if count > 0 {
		args = append(args, "COUNT", count)
	}
	return &ScanCmd{cmd: c.do(ctx, args...)}
}

// ---- command results ----

// Cmd 是通用命令结果。
type Cmd struct{ cmd *commandResult }

func (c *Cmd) Result() (any, error) { return c.cmd.result() }
func (c *Cmd) Val() any             { value, _ := c.cmd.result(); return value }
func (c *Cmd) Err() error           { _, err := c.cmd.result(); return err }
func (c *Cmd) Int64() (int64, error) {
	value, err := c.cmd.result()
	if err != nil {
		return 0, err
	}
	return toInt64(value)
}
func (c *Cmd) Int64Slice() ([]int64, error) {
	items, err := c.Slice()
	if err != nil {
		return nil, err
	}
	out := make([]int64, 0, len(items))
	for _, item := range items {
		value, err := toInt64(item)
		if err != nil {
			return nil, err
		}
		out = append(out, value)
	}
	return out, nil
}

func (c *Cmd) Slice() ([]any, error) {
	value, err := c.cmd.result()
	if err != nil {
		return nil, err
	}
	items, ok := value.([]any)
	if !ok {
		return nil, fmt.Errorf("redisx: expected array, got %T", value)
	}
	return items, nil
}

// StringCmd 是字符串结果。
type StringCmd struct{ cmd *commandResult }

func (c *StringCmd) Result() (string, error) {
	value, err := c.cmd.result()
	if err != nil {
		return "", err
	}
	text, ok := value.(string)
	if !ok {
		return "", fmt.Errorf("redisx: expected string, got %T", value)
	}
	return text, nil
}
func (c *StringCmd) Bytes() ([]byte, error) {
	text, err := c.Result()
	if err != nil {
		return nil, err
	}
	return []byte(text), nil
}
func (c *StringCmd) Val() string { value, _ := c.Result(); return value }
func (c *StringCmd) Err() error  { _, err := c.cmd.result(); return err }

// StatusCmd 是状态结果。
type StatusCmd struct{ cmd *commandResult }

func (c *StatusCmd) Result() (string, error) {
	value, err := c.cmd.result()
	if err != nil {
		return "", err
	}
	text, _ := value.(string)
	return text, nil
}
func (c *StatusCmd) Err() error  { _, err := c.cmd.result(); return err }
func (c *StatusCmd) Val() string { value, _ := c.Result(); return value }

// IntCmd 是整数结果。
type IntCmd struct{ cmd *commandResult }

func (c *IntCmd) Result() (int64, error) {
	value, err := c.cmd.result()
	if err != nil {
		return 0, err
	}
	return toInt64(value)
}
func (c *IntCmd) Err() error { _, err := c.cmd.result(); return err }
func (c *IntCmd) Val() int64 { value, _ := c.Result(); return value }

// BoolCmd 是布尔结果（Redis 1/0 或 OK/NIL）。
type BoolCmd struct{ cmd *commandResult }

func (c *BoolCmd) Result() (bool, error) {
	value, err := c.cmd.result()
	if err != nil {
		if errors.Is(err, Nil) {
			return false, nil
		}
		return false, err
	}
	switch typed := value.(type) {
	case int64:
		return typed == 1, nil
	case string:
		return strings.EqualFold(typed, "OK"), nil
	default:
		return false, fmt.Errorf("redisx: expected bool, got %T", value)
	}
}
func (c *BoolCmd) Err() error { _, err := c.cmd.result(); return err }
func (c *BoolCmd) Val() bool  { value, _ := c.Result(); return value }

// DurationCmd 是毫秒时长结果。
type DurationCmd struct{ cmd *commandResult }

func (c *DurationCmd) Result() (time.Duration, error) {
	value, err := c.cmd.result()
	if err != nil {
		return 0, err
	}
	ms, err := toInt64(value)
	if err != nil {
		return 0, err
	}
	if ms < 0 {
		return time.Duration(ms), nil // -1 无过期，-2 不存在
	}
	return time.Duration(ms) * time.Millisecond, nil
}
func (c *DurationCmd) Err() error { _, err := c.cmd.result(); return err }

// ScanCmd 是 SCAN 结果。
type ScanCmd struct{ cmd *commandResult }

func (c *ScanCmd) Result() ([]string, uint64, error) {
	value, err := c.cmd.result()
	if err != nil {
		return nil, 0, err
	}
	items, ok := value.([]any)
	if !ok || len(items) != 2 {
		return nil, 0, fmt.Errorf("redisx: invalid scan result")
	}
	cursor, _ := toUint64(items[0])
	rawKeys, _ := items[1].([]any)
	keys := make([]string, 0, len(rawKeys))
	for _, key := range rawKeys {
		if text, ok := key.(string); ok {
			keys = append(keys, text)
		}
	}
	return keys, cursor, nil
}
func (c *ScanCmd) Err() error { _, _, err := c.Result(); return err }

type commandResult struct {
	value any
	err   error
}

func (r *commandResult) result() (any, error) { return r.value, r.err }

// ---- protocol ----

func (c *Client) do(ctx context.Context, args ...any) *commandResult {
	if c == nil {
		return &commandResult{err: errors.New("redisx: nil client")}
	}
	if len(args) == 0 {
		return &commandResult{err: errors.New("redisx: empty command")}
	}
	conn, err := c.acquire(ctx)
	if err != nil {
		return &commandResult{err: err}
	}
	reusable := true
	defer func() { c.release(conn, reusable) }()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.conn.SetDeadline(deadline)
	} else {
		_ = conn.conn.SetDeadline(time.Now().Add(c.opts.ReadTimeout + c.opts.WriteTimeout))
	}
	if err := writeCommand(conn.rw.Writer, args); err != nil {
		reusable = false
		return &commandResult{err: err}
	}
	if err := conn.rw.Writer.Flush(); err != nil {
		reusable = false
		return &commandResult{err: err}
	}
	value, err := readReply(conn.rw.Reader)
	if err != nil {
		if !errors.Is(err, Nil) {
			reusable = false
		}
		return &commandResult{err: err}
	}
	return &commandResult{value: value}
}

func (c *Client) acquire(ctx context.Context) (*connection, error) {
	select {
	case conn := <-c.pool:
		return conn, nil
	default:
	}
	dialer := net.Dialer{Timeout: c.opts.DialTimeout}
	netConn, err := dialer.DialContext(ctx, "tcp", c.opts.Addr)
	if err != nil {
		return nil, err
	}
	conn := &connection{conn: netConn, rw: bufio.NewReadWriter(bufio.NewReader(netConn), bufio.NewWriter(netConn))}
	if c.opts.Password != "" {
		if err := c.auth(ctx, conn); err != nil {
			_ = netConn.Close()
			return nil, err
		}
	}
	if c.opts.DB != 0 {
		if err := writeCommand(conn.rw.Writer, []any{"SELECT", c.opts.DB}); err != nil {
			_ = netConn.Close()
			return nil, err
		}
		if err := conn.rw.Writer.Flush(); err != nil {
			_ = netConn.Close()
			return nil, err
		}
		if _, err := readReply(conn.rw.Reader); err != nil {
			_ = netConn.Close()
			return nil, err
		}
	}
	return conn, nil
}

func (c *Client) auth(ctx context.Context, conn *connection) error {
	args := []any{"AUTH", c.opts.Password}
	if err := writeCommand(conn.rw.Writer, args); err != nil {
		return err
	}
	if err := conn.rw.Writer.Flush(); err != nil {
		return err
	}
	_, err := readReply(conn.rw.Reader)
	return err
}

func (c *Client) release(conn *connection, reusable bool) {
	if conn == nil {
		return
	}
	if !reusable {
		_ = conn.conn.Close()
		return
	}
	_ = conn.conn.SetDeadline(time.Time{})
	select {
	case c.pool <- conn:
	default:
		_ = conn.conn.Close()
	}
}

func writeCommand(writer *bufio.Writer, args []any) error {
	if _, err := fmt.Fprintf(writer, "*%d\r\n", len(args)); err != nil {
		return err
	}
	for _, arg := range args {
		var data []byte
		switch typed := arg.(type) {
		case string:
			data = []byte(typed)
		case []byte:
			data = typed
		case int:
			data = []byte(strconv.Itoa(typed))
		case int64:
			data = []byte(strconv.FormatInt(typed, 10))
		case uint64:
			data = []byte(strconv.FormatUint(typed, 10))
		case time.Duration:
			data = []byte(strconv.FormatInt(typed.Milliseconds(), 10))
		default:
			data = []byte(fmt.Sprint(arg))
		}
		if _, err := fmt.Fprintf(writer, "$%d\r\n", len(data)); err != nil {
			return err
		}
		if _, err := writer.Write(data); err != nil {
			return err
		}
		if _, err := writer.WriteString("\r\n"); err != nil {
			return err
		}
	}
	return nil
}

func readReply(reader *bufio.Reader) (any, error) {
	line, err := reader.ReadString('\n')
	if err != nil {
		return nil, err
	}
	line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
	if line == "" {
		return nil, errors.New("redisx: empty reply")
	}
	switch line[0] {
	case '+':
		return line[1:], nil
	case '-':
		return nil, errors.New(line[1:])
	case ':':
		return strconv.ParseInt(line[1:], 10, 64)
	case '$':
		length, err := strconv.Atoi(line[1:])
		if err != nil {
			return nil, err
		}
		if length < 0 {
			return nil, Nil
		}
		data := make([]byte, length+2)
		if _, err := io.ReadFull(reader, data); err != nil {
			return nil, err
		}
		return string(data[:length]), nil
	case '*':
		count, err := strconv.Atoi(line[1:])
		if err != nil {
			return nil, err
		}
		if count < 0 {
			return nil, Nil
		}
		items := make([]any, count)
		for i := range items {
			item, err := readReply(reader)
			if err != nil && !errors.Is(err, Nil) {
				return nil, err
			}
			items[i] = item
		}
		return items, nil
	default:
		return nil, fmt.Errorf("redisx: unknown reply %q", line)
	}
}

func toInt64(value any) (int64, error) {
	switch typed := value.(type) {
	case int64:
		return typed, nil
	case string:
		return strconv.ParseInt(typed, 10, 64)
	default:
		return 0, fmt.Errorf("redisx: expected integer, got %T", value)
	}
}

func toUint64(value any) (uint64, error) {
	switch typed := value.(type) {
	case int64:
		return uint64(typed), nil
	case string:
		return strconv.ParseUint(typed, 10, 64)
	default:
		return 0, fmt.Errorf("redisx: expected integer, got %T", value)
	}
}
