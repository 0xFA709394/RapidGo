package mq

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/rapidgo/rapidgo/redisx"
	"github.com/rapidgo/rapidgo/uuid"

	"github.com/rapidgo/rapidgo/logx"
)

// RedisBusOptions 配置 Redis Streams 总线。
type RedisBusOptions struct {
	StartFromNewest bool          // 无 group 时从最新消息开始（$）；group 首次创建时也使用该起点
	ClaimIdle       time.Duration // group 未确认消息的自动领取空闲阈值，默认 30s
	Block           time.Duration // XREAD/XREADGROUP 阻塞时间，默认 2s
	MaxLen          int64         // XADD MAXLEN 近似值，0 表示不裁剪
	ConsumerPrefix  string        // 消费者名前缀，默认 rapidgo
}

// DefaultRedisBusOptions 返回默认选项。
func DefaultRedisBusOptions() RedisBusOptions {
	return RedisBusOptions{ClaimIdle: 30 * time.Second, Block: 2 * time.Second, ConsumerPrefix: "rapidgo"}
}

// RedisBus 基于 Redis Streams：
//   - Group 为空：广播语义，每个订阅者独立游标，不确认；
//   - Group 非空：消费组语义，同 group 分摊消息，成功后才 XACK；
//   - 失败消息保留 pending，空闲超过 ClaimIdle 后由 XAUTOCLAIM 重新投递。
type RedisBus struct {
	rdb  *redisx.Client
	log  *slog.Logger
	opts RedisBusOptions

	mu     sync.Mutex
	subs   map[*redisSubscription]struct{}
	closed bool
}

type redisSubscription struct {
	bus    *RedisBus
	cancel context.CancelFunc
	done   chan struct{}
	wg     sync.WaitGroup
	once   sync.Once
}

var _ Bus = (*RedisBus)(nil)

// NewRedisBus 创建 Redis Streams 总线。
func NewRedisBus(rdb *redisx.Client, opts RedisBusOptions, log *slog.Logger) (*RedisBus, error) {
	if rdb == nil {
		return nil, errors.New("mq: redis client required")
	}
	if opts.ClaimIdle < 0 || opts.Block < 0 || opts.MaxLen < 0 {
		return nil, errors.New("mq: redis stream options must not be negative")
	}
	if opts.ClaimIdle == 0 {
		opts.ClaimIdle = 30 * time.Second
	}
	if opts.Block == 0 {
		opts.Block = 2 * time.Second
	}
	if opts.ConsumerPrefix == "" {
		opts.ConsumerPrefix = "rapidgo"
	}
	if log == nil {
		log = slog.Default()
	}
	return &RedisBus{
		rdb:  rdb,
		log:  logx.Component(log, "mq-redis"),
		opts: opts,
		subs: map[*redisSubscription]struct{}{},
	}, nil
}

// Publish 使用 XADD 写入 Stream。
func (b *RedisBus) Publish(ctx context.Context, msg Message) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if msg.Topic == "" {
		return errors.New("mq: topic required")
	}
	b.mu.Lock()
	closed := b.closed
	b.mu.Unlock()
	if closed {
		return errors.New("mq: bus closed")
	}
	values := map[string]any{"value": string(msg.Value)}
	if len(msg.Key) > 0 {
		values["key"] = string(msg.Key)
	}
	if len(msg.Headers) > 0 {
		data, err := json.Marshal(msg.Headers)
		if err != nil {
			return fmt.Errorf("mq: marshal headers: %w", err)
		}
		values["headers"] = string(data)
	}
	args := &redisx.XAddArgs{Stream: msg.Topic, Values: values}
	if b.opts.MaxLen > 0 {
		args.MaxLen = b.opts.MaxLen
		args.Approx = true
	}
	if _, err := b.rdb.XAdd(ctx, args).Result(); err != nil {
		return fmt.Errorf("mq: redis xadd: %w", err)
	}
	return nil
}

// Subscribe 开始消费，返回 stop 用于提前停止。
func (b *RedisBus) Subscribe(ctx context.Context, opts SubscribeOptions, handler Handler) (func(), error) {
	if handler == nil {
		return nil, errors.New("mq: handler required")
	}
	if opts.Topic == "" {
		return nil, errors.New("mq: topic required")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil, errors.New("mq: bus closed")
	}
	b.mu.Unlock()

	concurrency := opts.Concurrency
	if concurrency < 1 {
		concurrency = 1
	}
	startID := "0"
	if b.opts.StartFromNewest {
		startID = "$"
	}
	if opts.Group != "" {
		if err := b.rdb.XGroupCreateMkStream(ctx, opts.Topic, opts.Group, startID).Err(); err != nil && !isBusyGroup(err) {
			return nil, fmt.Errorf("mq: create redis group: %w", err)
		}
	}

	subCtx, cancel := context.WithCancel(ctx)
	sub := &redisSubscription{bus: b, cancel: cancel, done: make(chan struct{})}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		cancel()
		return nil, errors.New("mq: bus closed")
	}
	b.subs[sub] = struct{}{}
	// 在持有 bus 锁时完成 wg.Add，避免 Close 在 worker 启动前调用 stop。
	if opts.Group == "" {
		sub.wg.Add(1)
		go b.consumeBroadcast(subCtx, sub, opts.Topic, handler)
	} else {
		for i := 0; i < concurrency; i++ {
			consumer := b.opts.ConsumerPrefix + "-" + uuid.NewString() + "-" + strconv.Itoa(i)
			sub.wg.Add(1)
			go b.consumeGroup(subCtx, sub, opts.Topic, opts.Group, consumer, handler)
		}
	}
	// 父 ctx 取消时清理订阅；该 watcher 不计入 wg，避免 stop 等待自身。
	go func() {
		<-subCtx.Done()
		sub.stop()
	}()
	b.mu.Unlock()
	return sub.stop, nil
}

func (s *redisSubscription) stop() {
	s.once.Do(func() {
		s.cancel()
		s.wg.Wait()
		close(s.done)
		s.bus.removeSubscription(s)
	})
}

func (b *RedisBus) removeSubscription(sub *redisSubscription) {
	b.mu.Lock()
	delete(b.subs, sub)
	b.mu.Unlock()
}

// Backlog 返回指定 topic 的积压：有 group 时返回 pending 数，否则返回 stream 长度。
func (b *RedisBus) Backlog(ctx context.Context, topic, group string) (int64, error) {
	if b == nil || b.rdb == nil {
		return 0, errors.New("mq: redis bus required")
	}
	if topic == "" {
		return 0, errors.New("mq: topic required")
	}
	if group == "" {
		return b.rdb.XLen(ctx, topic).Result()
	}
	return b.rdb.XPendingCount(ctx, topic, group).Result()
}

// Close 停止全部订阅并拒绝新请求。
func (b *RedisBus) Close() error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	b.closed = true
	subs := make([]*redisSubscription, 0, len(b.subs))
	for sub := range b.subs {
		subs = append(subs, sub)
	}
	b.mu.Unlock()
	for _, sub := range subs {
		sub.stop()
	}
	return nil
}

// HealthCheck 通过 PING 检查 Redis。
func (b *RedisBus) HealthCheck(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	b.mu.Lock()
	closed := b.closed
	b.mu.Unlock()
	if closed {
		return errors.New("mq: bus closed")
	}
	return b.rdb.Ping(ctx).Err()
}

func (b *RedisBus) consumeGroup(ctx context.Context, sub *redisSubscription, stream, group, consumer string, handler Handler) {
	defer sub.wg.Done()
	for {
		if ctx.Err() != nil {
			return
		}
		b.claimPending(ctx, group, consumer, stream, handler)
		result, err := b.rdb.XReadGroup(ctx, &redisx.XReadGroupArgs{
			Group:    group,
			Consumer: consumer,
			Streams:  []string{stream, ">"},
			Count:    10,
			Block:    b.opts.Block,
		}).Result()
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			if errors.Is(err, redisx.Nil) {
				continue
			}
			b.log.Warn("redis xreadgroup failed", "topic", stream, "err", err)
			time.Sleep(100 * time.Millisecond)
			continue
		}
		for _, item := range result {
			for _, message := range item.Messages {
				b.handleMessage(ctx, stream, group, message, handler)
			}
		}
	}
}

func (b *RedisBus) claimPending(ctx context.Context, group, consumer, stream string, handler Handler) {
	result, _, err := b.rdb.XAutoClaim(ctx, &redisx.XAutoClaimArgs{
		Stream:   stream,
		Group:    group,
		Consumer: consumer,
		MinIdle:  b.opts.ClaimIdle,
		Start:    "0-0",
		Count:    10,
	}).Result()
	if err != nil {
		if ctx.Err() == nil && !errors.Is(err, redisx.Nil) {
			b.log.Debug("redis xautoclaim failed", "topic", stream, "err", err)
		}
		return
	}
	for _, message := range result {
		b.handleMessage(ctx, stream, group, message, handler)
	}
}

func (b *RedisBus) handleMessage(ctx context.Context, stream, group string, message redisx.XMessage, handler Handler) {
	msg := redisMessage(stream, message)
	if err := handler(ctx, msg); err != nil {
		b.log.Error("handler error", "topic", stream, "id", message.ID, "err", err)
		return
	}
	if group != "" {
		if err := b.rdb.XAck(ctx, stream, group, message.ID).Err(); err != nil {
			b.log.Error("redis xack failed", "topic", stream, "id", message.ID, "err", err)
		}
	}
}

func (b *RedisBus) consumeBroadcast(ctx context.Context, sub *redisSubscription, stream string, handler Handler) {
	defer sub.wg.Done()
	lastID := "0"
	if b.opts.StartFromNewest {
		lastID = "$"
	}
	for {
		if ctx.Err() != nil {
			return
		}
		result, err := b.rdb.XRead(ctx, &redisx.XReadArgs{
			Streams: []string{stream, lastID},
			Count:   10,
			Block:   b.opts.Block,
		}).Result()
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			if errors.Is(err, redisx.Nil) {
				continue
			}
			b.log.Warn("redis xread failed", "topic", stream, "err", err)
			time.Sleep(100 * time.Millisecond)
			continue
		}
		for _, item := range result {
			for _, message := range item.Messages {
				lastID = message.ID
				if err := handler(ctx, redisMessage(stream, message)); err != nil {
					b.log.Error("handler error", "topic", stream, "id", message.ID, "err", err)
				}
			}
		}
	}
}

func redisMessage(stream string, message redisx.XMessage) Message {
	msg := Message{ID: message.ID, Topic: stream}
	if value, ok := message.Values["value"]; ok {
		msg.Value = []byte(fmt.Sprint(value))
	}
	if key, ok := message.Values["key"]; ok {
		msg.Key = []byte(fmt.Sprint(key))
	}
	if headers, ok := message.Values["headers"]; ok {
		_ = json.Unmarshal([]byte(fmt.Sprint(headers)), &msg.Headers)
	}
	return msg
}

func isBusyGroup(err error) bool {
	return err != nil && (strings.Contains(err.Error(), "BUSYGROUP") || strings.Contains(err.Error(), "busy group"))
}
