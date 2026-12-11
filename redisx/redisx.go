// Package redisx 是框架内置的轻量 RESP2 Redis 客户端，用于逐步替换 go-redis。
// 当前覆盖 GET/SET/SETNX/DEL/INCR/EXPIRE/EXISTS/GETDEL/PING/EVAL 等基础命令。
package redisx

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	goredis "github.com/redis/go-redis/v9"

	"github.com/rapidgo/rapidgo/metrics"
)

// Nil 表示 key 不存在。
var Nil = errors.New("redisx: nil")

// Options 配置客户端。
type Options struct {
	Addr                string
	Password            string
	DB                  int
	Driver              string // redisx（默认）| go-redis
	DialTimeout         time.Duration
	ReadTimeout         time.Duration
	WriteTimeout        time.Duration
	PoolSize            int
	IdleCheckInterval   time.Duration // 空闲超过该时长后复用前 PING 校验，0=不检查
	TLSConfig           *tls.Config   // 非空时启用 TLS（含证书/最低版本）
	SlowQueryThreshold  time.Duration // 超过该耗时的命令回调 SlowLog；0=关闭
	SlowLog             func(command string, duration time.Duration)
	SlowLogMaxPerSecond int // 慢命令日志每秒上限；0=不限制
}

const (
	// DriverNative 使用框架内置 RESP2 实现。
	DriverNative = "redisx"
	// DriverGoRedis 使用 go-redis 实现（兼容旧部署/高级特性）。
	DriverGoRedis = "go-redis"
)

// Client 是并发安全的 Redis 客户端。
type Client struct {
	opts    Options
	mu      sync.Mutex
	pool    chan *connection
	sem     chan struct{}
	goRedis *goredis.Client

	active       atomic.Int64
	waitCount    atomic.Int64
	waitDuration atomic.Int64
	metrics      *metrics.Metrics

	slowMu     sync.Mutex
	slowWindow time.Time
	slowCount  int
}

type connection struct {
	conn     net.Conn
	rw       *bufio.ReadWriter
	lastUsed time.Time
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
	if opts.Driver == "" || opts.Driver == "native" {
		opts.Driver = DriverNative
	}
	client := &Client{opts: opts, pool: make(chan *connection, opts.PoolSize), sem: make(chan struct{}, opts.PoolSize)}
	if opts.Driver == DriverGoRedis {
		client.goRedis = goredis.NewClient(&goredis.Options{
			Addr: opts.Addr, Password: opts.Password, DB: opts.DB,
			DialTimeout: opts.DialTimeout, ReadTimeout: opts.ReadTimeout,
			WriteTimeout: opts.WriteTimeout, PoolSize: opts.PoolSize, Protocol: 2,
			TLSConfig: opts.TLSConfig,
		})
	}
	return client
}

// PoolStats 是连接池快照。
type PoolStats struct {
	Open         int
	Idle         int
	InUse        int
	WaitCount    int64
	WaitDuration time.Duration
}

func (c *Client) allowSlowLog() bool {
	limit := c.opts.SlowLogMaxPerSecond
	if limit <= 0 {
		return true
	}
	now := time.Now()
	c.slowMu.Lock()
	defer c.slowMu.Unlock()
	if now.Sub(c.slowWindow) >= time.Second {
		c.slowWindow = now
		c.slowCount = 0
	}
	if c.slowCount >= limit {
		if c.metrics != nil {
			c.metrics.RecordRedisSlowLogDrop()
		}
		return false
	}
	c.slowCount++
	return true
}

// WithMetrics 绑定命令指标。
func (c *Client) WithMetrics(m *metrics.Metrics) *Client {
	c.metrics = m
	return c
}

// PoolStats 返回连接池快照。
func (c *Client) PoolStats() PoolStats {
	if c.goRedis != nil {
		stats := c.goRedis.PoolStats()
		inUse := int(stats.TotalConns) - int(stats.IdleConns)
		if inUse < 0 {
			inUse = 0
		}
		return PoolStats{
			Open: int(stats.TotalConns), Idle: int(stats.IdleConns), InUse: inUse,
			WaitCount: int64(stats.WaitCount), WaitDuration: time.Duration(stats.WaitDurationNs),
		}
	}
	idle := len(c.pool)
	active := int(c.active.Load())
	return PoolStats{
		Open: active + idle, Idle: idle, InUse: active,
		WaitCount: c.waitCount.Load(), WaitDuration: time.Duration(c.waitDuration.Load()),
	}
}

// Close 关闭全部连接。
func (c *Client) Close() error {
	if c == nil {
		return nil
	}
	if c.goRedis != nil {
		return c.goRedis.Close()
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

// Driver 返回实际使用的驱动。
func (c *Client) Driver() string {
	if c == nil {
		return ""
	}
	return c.opts.Driver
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

func (c *Client) do(ctx context.Context, args ...any) (result *commandResult) {
	started := time.Now()
	command := ""
	if len(args) > 0 {
		command = strings.ToUpper(fmt.Sprint(args[0]))
	}
	defer func() {
		elapsed := time.Since(started)
		if c != nil && c.metrics != nil && command != "" {
			c.metrics.RecordRedisCommand(command, elapsed, result.err)
		}
		if c != nil && c.opts.SlowQueryThreshold > 0 && elapsed >= c.opts.SlowQueryThreshold && c.opts.SlowLog != nil && c.allowSlowLog() {
			c.opts.SlowLog(command, elapsed)
		}
	}()
	if c == nil {
		return &commandResult{err: errors.New("redisx: nil client")}
	}
	if len(args) == 0 {
		return &commandResult{err: errors.New("redisx: empty command")}
	}
	if c.goRedis != nil {
		value, err := c.goRedis.Do(ctx, args...).Result()
		if errors.Is(err, goredis.Nil) {
			err = Nil
		}
		return &commandResult{value: value, err: err}
	}
	return c.doNative(ctx, args...)
}

func (c *Client) doNative(ctx context.Context, args ...any) *commandResult {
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
	// sem 同时限制活跃连接总数，避免连接池被高并发无限放大。
	select {
	case c.sem <- struct{}{}:
	default:
		started := time.Now()
		select {
		case c.sem <- struct{}{}:
			c.waitCount.Add(1)
			c.waitDuration.Add(int64(time.Since(started)))
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	conn, err := c.acquireConn(ctx)
	if err != nil {
		<-c.sem
		return nil, err
	}
	c.active.Add(1)
	return conn, nil
}

func (c *Client) acquireConn(ctx context.Context) (*connection, error) {
	select {
	case conn := <-c.pool:
		if c.opts.IdleCheckInterval <= 0 || time.Since(conn.lastUsed) < c.opts.IdleCheckInterval {
			return conn, nil
		}
		if err := c.checkIdle(ctx, conn); err == nil {
			return conn, nil
		}
		_ = conn.conn.Close()
	default:
	}
	dialer := net.Dialer{Timeout: c.opts.DialTimeout}
	var netConn net.Conn
	var err error
	if c.opts.TLSConfig != nil {
		tlsDialer := tls.Dialer{NetDialer: &dialer, Config: c.opts.TLSConfig}
		netConn, err = tlsDialer.DialContext(ctx, "tcp", c.opts.Addr)
	} else {
		netConn, err = dialer.DialContext(ctx, "tcp", c.opts.Addr)
	}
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

func (c *Client) checkIdle(ctx context.Context, conn *connection) error {
	deadline := time.Now().Add(c.opts.ReadTimeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	_ = conn.conn.SetDeadline(deadline)
	_, err := connCommand(ctx, conn, "PING")
	_ = conn.conn.SetDeadline(time.Time{})
	return err
}

func (c *Client) release(conn *connection, reusable bool) {
	if conn == nil {
		return
	}
	c.active.Add(-1)
	defer func() { <-c.sem }()
	if !reusable {
		_ = conn.conn.Close()
		return
	}
	conn.lastUsed = time.Now()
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

// ---- sorted sets ----

// Z 是 sorted set 成员及分数。
type Z struct {
	Score  float64
	Member any
}

// ZRangeBy 是 ZRANGEBYSCORE 参数。
type ZRangeBy struct {
	Min, Max      string
	Offset, Count int64
}

// ZAdd 添加成员。
func (c *Client) ZAdd(ctx context.Context, key string, members ...Z) *IntCmd {
	args := []any{"ZADD", key}
	for _, member := range members {
		args = append(args, formatFloat(member.Score), member.Member)
	}
	return &IntCmd{cmd: c.do(ctx, args...)}
}

// ZRem 删除成员。
func (c *Client) ZRem(ctx context.Context, key string, members ...string) *IntCmd {
	args := []any{"ZREM", key}
	for _, member := range members {
		args = append(args, member)
	}
	return &IntCmd{cmd: c.do(ctx, args...)}
}

// ZRemRangeByScore 按分数范围删除。
func (c *Client) ZRemRangeByScore(ctx context.Context, key, min, max string) *IntCmd {
	return &IntCmd{cmd: c.do(ctx, "ZREMRANGEBYSCORE", key, min, max)}
}

// ZRangeByScoreWithScores 按分数升序读取成员与分数。
func (c *Client) ZRangeByScoreWithScores(ctx context.Context, key string, by *ZRangeBy) *ZSliceCmd {
	cmd := zrangeArgs(key, by)
	cmd = append(cmd, "WITHSCORES")
	return &ZSliceCmd{cmd: c.do(ctx, cmd...)}
}

// ZSliceCmd 是 sorted set 结果。
type ZSliceCmd struct{ cmd *commandResult }

func (c *ZSliceCmd) Result() ([]Z, error) {
	value, err := c.cmd.result()
	if err != nil {
		return nil, err
	}
	items, ok := value.([]any)
	if !ok {
		return nil, fmt.Errorf("redisx: expected sorted set array, got %T", value)
	}
	out := make([]Z, 0, len(items)/2)
	for i := 0; i+1 < len(items); i += 2 {
		member, ok := items[i].(string)
		if !ok {
			return nil, fmt.Errorf("redisx: invalid sorted set member")
		}
		score, err := toFloat64(items[i+1])
		if err != nil {
			return nil, err
		}
		out = append(out, Z{Score: score, Member: member})
	}
	return out, nil
}
func (c *ZSliceCmd) Err() error { _, err := c.Result(); return err }

func zrangeArgs(key string, by *ZRangeBy) []any {
	min, max := "-inf", "+inf"
	if by != nil && by.Min != "" {
		min = by.Min
	}
	if by != nil && by.Max != "" {
		max = by.Max
	}
	args := []any{"ZRANGEBYSCORE", key, min, max}
	if by != nil && by.Count > 0 {
		args = append(args, "LIMIT", by.Offset, by.Count)
	}
	return args
}

func formatFloat(value float64) string { return strconv.FormatFloat(value, 'f', -1, 64) }

func toFloat64(value any) (float64, error) {
	switch typed := value.(type) {
	case float64:
		return typed, nil
	case int64:
		return float64(typed), nil
	case string:
		return strconv.ParseFloat(typed, 64)
	default:
		return 0, fmt.Errorf("redisx: expected float, got %T", value)
	}
}

// ---- transactions ----

// TxFailedErr 表示 WATCH 的 key 被其他客户端修改，事务未执行。
var TxFailedErr = errors.New("redisx: transaction failed")

// Tx 是 WATCH 事务句柄。
type Tx struct {
	client   *Client
	exec     func(context.Context, ...any) (any, error)
	executed bool
	broken   bool
}

// Watch 监视 keys，并在 fn 内提供事务句柄。
func (c *Client) Watch(ctx context.Context, fn func(*Tx) error, keys ...string) error {
	if c == nil || fn == nil {
		return errors.New("redisx: client and watch function required")
	}
	if c.goRedis != nil {
		conn := c.goRedis.Conn()
		if conn == nil {
			return errors.New("redisx: go-redis connection unavailable")
		}
		defer conn.Close()
		tx := &Tx{client: c, exec: func(ctx context.Context, args ...any) (any, error) {
			value, err := conn.Do(ctx, args...).Result()
			if errors.Is(err, goredis.Nil) {
				err = Nil
			}
			return value, err
		}}
		return c.watchTx(ctx, tx, fn, keys)
	}
	conn, err := c.acquire(ctx)
	if err != nil {
		return err
	}
	reusable := true
	defer func() { c.release(conn, reusable) }()
	tx := &Tx{client: c, exec: func(ctx context.Context, args ...any) (any, error) {
		return connCommand(ctx, conn, args...)
	}}
	if err := c.watchTx(ctx, tx, fn, keys); err != nil {
		if tx.broken {
			reusable = false
		}
		return err
	}
	if tx.broken {
		reusable = false
	}
	return nil
}

func (c *Client) watchTx(ctx context.Context, tx *Tx, fn func(*Tx) error, keys []string) error {
	if len(keys) > 0 {
		args := []any{"WATCH"}
		for _, key := range keys {
			args = append(args, key)
		}
		if _, err := tx.command(ctx, args...); err != nil {
			tx.broken = true
			return err
		}
	}
	if err := fn(tx); err != nil {
		if !tx.executed {
			if _, unwatchErr := tx.command(ctx, "UNWATCH"); unwatchErr != nil {
				tx.broken = true
			}
		}
		return err
	}
	if !tx.executed {
		if _, err := tx.command(ctx, "UNWATCH"); err != nil {
			tx.broken = true
			return err
		}
	}
	return nil
}

func connCommand(ctx context.Context, conn *connection, args ...any) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := writeCommand(conn.rw.Writer, args); err != nil {
		return nil, err
	}
	if err := conn.rw.Writer.Flush(); err != nil {
		return nil, err
	}
	return readReply(conn.rw.Reader)
}

// ZRangeByScoreWithScores 在事务连接上执行。
func (t *Tx) ZRangeByScoreWithScores(ctx context.Context, key string, by *ZRangeBy) *ZSliceCmd {
	cmd := zrangeArgs(key, by)
	cmd = append(cmd, "WITHSCORES")
	value, err := t.command(ctx, cmd...)
	return &ZSliceCmd{cmd: &commandResult{value: value, err: err}}
}

// Pipelined 在 MULTI/EXEC 中执行队列命令。
func (t *Tx) Pipelined(ctx context.Context, fn func(*Pipeline) error) ([]any, error) {
	if t == nil || t.exec == nil || fn == nil {
		return nil, errors.New("redisx: transaction and function required")
	}
	pipeline := &Pipeline{}
	if err := fn(pipeline); err != nil {
		return nil, err
	}
	if _, err := t.command(ctx, "MULTI"); err != nil {
		t.broken = true
		return nil, err
	}
	for _, command := range pipeline.commands {
		if _, err := t.command(ctx, command...); err != nil {
			t.broken = true
			return nil, err
		}
	}
	value, err := t.command(ctx, "EXEC")
	t.executed = true
	if err != nil {
		if errors.Is(err, Nil) {
			return nil, TxFailedErr
		}
		t.broken = true
		return nil, err
	}
	if value == nil {
		return nil, TxFailedErr
	}
	items, ok := value.([]any)
	if !ok {
		t.broken = true
		return nil, fmt.Errorf("redisx: invalid EXEC response %T", value)
	}
	for _, item := range items {
		if err, ok := item.(error); ok {
			return nil, err
		}
	}
	return items, nil
}

func (t *Tx) command(ctx context.Context, args ...any) (any, error) {
	if t == nil || t.exec == nil {
		return nil, errors.New("redisx: transaction not initialized")
	}
	return t.exec(ctx, args...)
}

// Pipeline 在事务内排队命令。
type Pipeline struct{ commands [][]any }

// Set 排队 SET。
func (p *Pipeline) Set(_ context.Context, key string, value any, ttl time.Duration) *StatusCmd {
	args := []any{"SET", key, value}
	if ttl > 0 {
		args = append(args, "PX", ttl.Milliseconds())
	}
	p.commands = append(p.commands, args)
	return &StatusCmd{cmd: &commandResult{value: "QUEUED"}}
}

// Del 排队 DEL。
func (p *Pipeline) Del(_ context.Context, keys ...string) *IntCmd {
	args := []any{"DEL"}
	for _, key := range keys {
		args = append(args, key)
	}
	p.commands = append(p.commands, args)
	return &IntCmd{cmd: &commandResult{value: int64(0)}}
}

// Pipeline 提供普通 pipeline（非事务）；当前 auth 使用事务 pipeline。
func (c *Client) Pipeline() *PlainPipeline { return &PlainPipeline{client: c} }

// PlainPipeline 是普通 pipeline 队列。
type PlainPipeline struct {
	client   *Client
	commands [][]any
	results  []any
	err      error
}

func (p *PlainPipeline) Set(ctx context.Context, key string, value any, ttl time.Duration) *StatusCmd {
	args := []any{"SET", key, value}
	if ttl > 0 {
		args = append(args, "PX", ttl.Milliseconds())
	}
	p.commands = append(p.commands, args)
	return &StatusCmd{cmd: &commandResult{value: "QUEUED"}}
}

func (p *PlainPipeline) Del(ctx context.Context, keys ...string) *IntCmd {
	args := []any{"DEL"}
	for _, key := range keys {
		args = append(args, key)
	}
	p.commands = append(p.commands, args)
	return &IntCmd{cmd: &commandResult{value: int64(0)}}
}

// Exec 发送全部命令。
func (p *PlainPipeline) Exec(ctx context.Context) ([]any, error) {
	if p.err != nil {
		return nil, p.err
	}
	items := make([]any, 0, len(p.commands))
	for _, command := range p.commands {
		result := p.client.do(ctx, command...)
		value, err := result.result()
		if err != nil {
			return nil, err
		}
		items = append(items, value)
	}
	return items, nil
}

// ---- streams ----

// XAddArgs 配置 XADD。
type XAddArgs struct {
	Stream string
	MaxLen int64
	Approx bool
	Values map[string]any
}

// XMessage 是 Stream 消息。
type XMessage struct {
	ID     string
	Values map[string]any
}

// XStream 是 XREAD/XREADGROUP 返回的流。
type XStream struct {
	Stream   string
	Messages []XMessage
}

// XReadArgs 配置 XREAD。
type XReadArgs struct {
	Streams []string
	Count   int64
	Block   time.Duration
}

// XReadGroupArgs 配置 XREADGROUP。
type XReadGroupArgs struct {
	Group    string
	Consumer string
	Streams  []string
	Count    int64
	Block    time.Duration
}

// XAutoClaimArgs 配置 XAUTOCLAIM。
type XAutoClaimArgs struct {
	Stream   string
	Group    string
	Consumer string
	Start    string
	MinIdle  time.Duration
	Count    int64
}

// XAdd 追加 Stream 消息。
func (c *Client) XAdd(ctx context.Context, args *XAddArgs) *StringCmd {
	if args == nil {
		return &StringCmd{cmd: &commandResult{err: errors.New("redisx: XAddArgs required")}}
	}
	command := []any{"XADD", args.Stream}
	if args.MaxLen > 0 {
		if args.Approx {
			command = append(command, "MAXLEN", "~", args.MaxLen)
		} else {
			command = append(command, "MAXLEN", args.MaxLen)
		}
	}
	command = append(command, "*")
	keys := make([]string, 0, len(args.Values))
	for key := range args.Values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		command = append(command, key, args.Values[key])
	}
	return &StringCmd{cmd: c.do(ctx, command...)}
}

// XGroupCreateMkStream 创建消费组（流不存在时创建）。
func (c *Client) XGroupCreateMkStream(ctx context.Context, stream, group, start string) *StatusCmd {
	return &StatusCmd{cmd: c.do(ctx, "XGROUP", "CREATE", stream, group, start, "MKSTREAM")}
}

// XAck 确认消息。
func (c *Client) XAck(ctx context.Context, stream, group string, ids ...string) *IntCmd {
	command := []any{"XACK", stream, group}
	for _, id := range ids {
		command = append(command, id)
	}
	return &IntCmd{cmd: c.do(ctx, command...)}
}

// XRead 读取 Stream。
func (c *Client) XRead(ctx context.Context, args *XReadArgs) *XStreamSliceCmd {
	if args == nil || len(args.Streams) < 2 {
		return &XStreamSliceCmd{cmd: &commandResult{err: errors.New("redisx: XReadArgs streams required")}}
	}
	command := []any{"XREAD"}
	if args.Count > 0 {
		command = append(command, "COUNT", args.Count)
	}
	if args.Block > 0 {
		command = append(command, "BLOCK", args.Block.Milliseconds())
	}
	command = append(command, "STREAMS")
	for _, stream := range args.Streams {
		command = append(command, stream)
	}
	return &XStreamSliceCmd{cmd: c.do(ctx, command...)}
}

// XReadGroup 消费组读取。
func (c *Client) XReadGroup(ctx context.Context, args *XReadGroupArgs) *XStreamSliceCmd {
	if args == nil || len(args.Streams) < 2 || args.Group == "" || args.Consumer == "" {
		return &XStreamSliceCmd{cmd: &commandResult{err: errors.New("redisx: invalid XReadGroupArgs")}}
	}
	command := []any{"XREADGROUP", "GROUP", args.Group, args.Consumer}
	if args.Count > 0 {
		command = append(command, "COUNT", args.Count)
	}
	if args.Block > 0 {
		command = append(command, "BLOCK", args.Block.Milliseconds())
	}
	command = append(command, "STREAMS")
	for _, stream := range args.Streams {
		command = append(command, stream)
	}
	return &XStreamSliceCmd{cmd: c.do(ctx, command...)}
}

// XAutoClaim 领取空闲 pending 消息。
func (c *Client) XAutoClaim(ctx context.Context, args *XAutoClaimArgs) *XAutoClaimCmd {
	if args == nil {
		return &XAutoClaimCmd{cmd: &commandResult{err: errors.New("redisx: XAutoClaimArgs required")}}
	}
	command := []any{"XAUTOCLAIM", args.Stream, args.Group, args.Consumer, args.MinIdle.Milliseconds(), args.Start}
	if args.Count > 0 {
		command = append(command, "COUNT", args.Count)
	}
	return &XAutoClaimCmd{cmd: c.do(ctx, command...)}
}

// XStreamSliceCmd 是 XREAD/XREADGROUP 结果。
type XStreamSliceCmd struct{ cmd *commandResult }

func (c *XStreamSliceCmd) Result() ([]XStream, error) {
	value, err := c.cmd.result()
	if err != nil {
		return nil, err
	}
	if value == nil {
		return nil, Nil
	}
	streams, ok := value.([]any)
	if !ok {
		return nil, fmt.Errorf("redisx: invalid stream response %T", value)
	}
	return parseXStreams(streams)
}
func (c *XStreamSliceCmd) Err() error { _, err := c.Result(); return err }

// XAutoClaimCmd 是 XAUTOCLAIM 结果。
type XAutoClaimCmd struct{ cmd *commandResult }

func (c *XAutoClaimCmd) Result() ([]XMessage, string, error) {
	value, err := c.cmd.result()
	if err != nil {
		return nil, "", err
	}
	items, ok := value.([]any)
	if !ok || len(items) < 2 {
		return nil, "", fmt.Errorf("redisx: invalid xautoclaim response")
	}
	next, _ := items[0].(string)
	messages, err := parseXMessages(items[1])
	if err != nil {
		return nil, "", err
	}
	return messages, next, nil
}
func (c *XAutoClaimCmd) Err() error { _, _, err := c.Result(); return err }

func parseXStreams(items []any) ([]XStream, error) {
	streams := make([]XStream, 0, len(items))
	for _, raw := range items {
		pair, ok := raw.([]any)
		if !ok || len(pair) != 2 {
			return nil, fmt.Errorf("redisx: invalid stream entry")
		}
		name, _ := pair[0].(string)
		messages, err := parseXMessages(pair[1])
		if err != nil {
			return nil, err
		}
		streams = append(streams, XStream{Stream: name, Messages: messages})
	}
	return streams, nil
}

func parseXMessages(value any) ([]XMessage, error) {
	rawMessages, ok := value.([]any)
	if !ok {
		return nil, fmt.Errorf("redisx: invalid stream messages")
	}
	messages := make([]XMessage, 0, len(rawMessages))
	for _, raw := range rawMessages {
		fields, ok := raw.([]any)
		if !ok || len(fields) != 2 {
			return nil, fmt.Errorf("redisx: invalid stream message")
		}
		id, _ := fields[0].(string)
		values, _ := fields[1].([]any)
		message := XMessage{ID: id, Values: map[string]any{}}
		for i := 0; i+1 < len(values); i += 2 {
			key, _ := values[i].(string)
			message.Values[key] = values[i+1]
		}
		messages = append(messages, message)
	}
	return messages, nil
}

// XLen 返回 Stream 长度。
func (c *Client) XLen(ctx context.Context, stream string) *IntCmd {
	return &IntCmd{cmd: c.do(ctx, "XLEN", stream)}
}

// XPendingCount 返回消费组 pending 消息数（XPENDING 摘要第一项）。
func (c *Client) XPendingCount(ctx context.Context, stream, group string) *IntCmd {
	return &IntCmd{cmd: c.pendingSummary(ctx, stream, group)}
}

func (c *Client) pendingSummary(ctx context.Context, stream, group string) *commandResult {
	result := c.do(ctx, "XPENDING", stream, group)
	value, err := result.result()
	if err != nil {
		return &commandResult{err: err}
	}
	items, ok := value.([]any)
	if !ok || len(items) == 0 {
		return &commandResult{err: fmt.Errorf("redisx: invalid xpending response")}
	}
	return &commandResult{value: items[0]}
}
