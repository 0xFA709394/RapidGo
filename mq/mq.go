// Package mq 消息总线抽象：Publish/Subscribe 接口 + memory（进程内，默认）、
// kafka（segmentio/kafka-go）与 Redis Streams 三种实现。
//
// 语义差异说明：
//   - memory：广播语义，每个 Subscribe 调用都会收到消息副本（适合开发/单机）
//   - kafka：消费组语义，同 group 的多个实例分摊消息（横向扩容）
package mq

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"

	kafka "github.com/segmentio/kafka-go"
	"github.com/segmentio/kafka-go/sasl"
	"github.com/segmentio/kafka-go/sasl/plain"

	"github.com/rapidgo/rapidgo/config"
	"github.com/rapidgo/rapidgo/internal/tlsutil"
	"github.com/rapidgo/rapidgo/logx"
	"github.com/rapidgo/rapidgo/metrics"
)

// Message 消息体。
type Message struct {
	ID      string // 消费位点/消息 ID（kafka offset、redis stream id 等，生产者可为空）
	Topic   string
	Key     []byte // 分区键（kafka/redis 用）
	Value   []byte
	Headers map[string]string
}

// Handler 消费处理函数；kafka 下返回 error 不提交位移（重试语义由业务保证）。
type Handler func(ctx context.Context, msg Message) error

// SubscribeOptions 订阅参数。
type SubscribeOptions struct {
	Topic           string
	Group           string // kafka 消费组；为空则各订阅者独立位点（广播）
	StartFromNewest bool   // kafka 且无 Group 时生效：从最新消息开始（跳过历史）
	Concurrency     int    // 消费并发度（kafka reader 数量），默认 1
}

// Bus 消息总线。
type Bus interface {
	Publish(ctx context.Context, msg Message) error
	// Subscribe 开始消费，阻塞至 ctx 取消或致命错误；返回 stop 用于提前停止。
	Subscribe(ctx context.Context, opts SubscribeOptions, handler Handler) (stop func(), err error)
}

// NewBus 按配置创建总线。
func NewBus(cfg config.MQ, log *slog.Logger) (Bus, error) {
	var bus Bus
	var err error
	switch cfg.Driver {
	case "", "memory":
		bus = NewMemoryBus(log)
	case "kafka":
		bus, err = NewKafkaBusWithConfig(cfg, log)
	default:
		return nil, fmt.Errorf("mq: unsupported driver %q (memory|kafka)", cfg.Driver)
	}
	if err != nil {
		return nil, err
	}
	if cfg.MaxMessageBytes > 0 {
		return &limitedBus{Bus: bus, max: cfg.MaxMessageBytes}, nil
	}
	return bus, nil
}

// ErrMessageTooLarge 表示消息超过配置的单条上限。
var ErrMessageTooLarge = errors.New("mq: message too large")

type limitedBus struct {
	Bus
	max int64
}

func (b *limitedBus) Publish(ctx context.Context, msg Message) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if messageSize(msg) > b.max {
		return fmt.Errorf("%w: limit=%d", ErrMessageTooLarge, b.max)
	}
	return b.Bus.Publish(ctx, msg)
}

func (b *limitedBus) Close() error {
	if closer, ok := b.Bus.(closer); ok {
		return closer.Close()
	}
	return nil
}

func (b *limitedBus) HealthCheck(ctx context.Context) error {
	if checker, ok := b.Bus.(healthChecker); ok {
		return checker.HealthCheck(ctx)
	}
	return nil
}

func messageSize(msg Message) int64 {
	size := int64(len(msg.Topic) + len(msg.Key) + len(msg.Value))
	for key, value := range msg.Headers {
		size += int64(len(key) + len(value))
	}
	return size
}

// ---- memory 实现 ----

// ErrSubscriberQueueFull 表示至少一个进程内订阅队列已满，本次消息未被该订阅者接受。
var ErrSubscriberQueueFull = errors.New("mq: subscriber queue full")

// MemoryBus 进程内广播总线：每个订阅者独立队列，Publish 扇出到全部订阅者。
type MemoryBus struct {
	mu      sync.Mutex
	subs    map[string][]*memorySub // topic -> subs
	closed  bool
	log     *slog.Logger
	metrics *metrics.Metrics
}

type memorySub struct {
	topic     string
	ch        chan Message
	closeOnce sync.Once
}

// NewMemoryBus 创建进程内总线。
func NewMemoryBus(log *slog.Logger) *MemoryBus {
	if log == nil {
		log = slog.Default()
	}
	return &MemoryBus{
		subs: map[string][]*memorySub{},
		log:  logx.Component(log, "mq-memory"),
	}
}

// Publish 扇出消息到该 topic 的全部订阅者（非阻塞）。任一队列满时返回
// ErrSubscriberQueueFull，让 Outbox 或调用方可以重试，不再静默报告成功。
func (b *MemoryBus) Publish(ctx context.Context, msg Message) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return fmt.Errorf("mq: bus closed")
	}
	var errs []error
	for _, sub := range b.subs[msg.Topic] {
		select {
		case sub.ch <- msg:
		default:
			b.log.Warn("subscriber queue full, message rejected", "topic", msg.Topic)
			errs = append(errs, fmt.Errorf("%w: topic %s", ErrSubscriberQueueFull, msg.Topic))
		}
	}
	b.updateQueueDepthLocked(msg.Topic)
	return errors.Join(errs...)
}

// WithMetrics 设置进程内订阅队列深度指标。
func (b *MemoryBus) WithMetrics(m *metrics.Metrics) *MemoryBus {
	b.metrics = m
	return b
}

// Subscribe 注册订阅者并开始消费；handler 在独立 goroutine 中顺序执行。
func (b *MemoryBus) Subscribe(ctx context.Context, opts SubscribeOptions, handler Handler) (func(), error) {
	sub := &memorySub{topic: opts.Topic, ch: make(chan Message, 1024)}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil, fmt.Errorf("mq: bus closed")
	}
	b.subs[opts.Topic] = append(b.subs[opts.Topic], sub)
	b.mu.Unlock()

	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-ctx.Done():
				return
			case msg, ok := <-sub.ch:
				if !ok {
					return
				}
				b.mu.Lock()
				b.updateQueueDepthLocked(msg.Topic)
				b.mu.Unlock()
				if err := handler(ctx, msg); err != nil {
					b.log.Error("handler error", "topic", msg.Topic, "err", err)
				}
			}
		}
	}()
	return func() {
		b.mu.Lock()
		subs := b.subs[opts.Topic]
		for i, s := range subs {
			if s == sub {
				b.subs[opts.Topic] = append(subs[:i], subs[i+1:]...)
				break
			}
		}
		sub.closeOnce.Do(func() { close(sub.ch) })
		b.mu.Unlock()
	}, nil
}

// Close 关闭总线并唤醒全部订阅 goroutine（后续 Publish/Subscribe 返回错误）。
func (b *MemoryBus) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closed = true
	for _, subscribers := range b.subs {
		for _, sub := range subscribers {
			sub.closeOnce.Do(func() { close(sub.ch) })
		}
	}
	if b.metrics != nil {
		for topic := range b.subs {
			b.metrics.RecordMQQueueDepth(topic, 0)
		}
	}
	b.subs = map[string][]*memorySub{}
	return nil
}

func (b *MemoryBus) updateQueueDepthLocked(topic string) {
	if b.metrics == nil {
		return
	}
	depth := 0
	for _, sub := range b.subs[topic] {
		depth += len(sub.ch)
	}
	b.metrics.RecordMQQueueDepth(topic, depth)
}

// ---- kafka 实现 ----

// KafkaBacklogLimit 配置 Kafka 健康检查的 backlog 上限。
type KafkaBacklogLimit struct {
	Topic string
	Group string
	Max   int64
}

// KafkaBus Kafka 总线。按 topic 复用底层 writer（连接复用 + 内部批量），
// 应用停机时应调用 Close 释放全部生产者连接。
type KafkaBus struct {
	brokers      []string
	log          *slog.Logger
	transport    *kafka.Transport
	dialer       *kafka.Dialer
	metrics      *metrics.Metrics
	backlogLimit *KafkaBacklogLimit

	mu      sync.Mutex
	writers map[string]*kafka.Writer
}

// NewKafkaBus 创建 Kafka 总线。
func NewKafkaBus(brokers []string, log *slog.Logger) (*KafkaBus, error) {
	return NewKafkaBusWithConfig(config.MQ{Brokers: brokers}, log)
}

// NewKafkaBusWithConfig 按全局 MQ 配置创建 Kafka 总线，支持 TLS/SASL。
func NewKafkaBusWithConfig(cfg config.MQ, log *slog.Logger) (*KafkaBus, error) {
	if len(cfg.Brokers) == 0 {
		return nil, fmt.Errorf("mq: kafka brokers required")
	}
	if log == nil {
		log = slog.Default()
	}
	tlsConfig, mechanism, err := kafkaSecurity(cfg.Kafka)
	if err != nil {
		return nil, err
	}
	transport := &kafka.Transport{TLS: tlsConfig, SASL: mechanism}
	dialer := &kafka.Dialer{Timeout: 10 * time.Second, TLS: tlsConfig, SASLMechanism: mechanism}
	return &KafkaBus{
		brokers: cfg.Brokers, log: logx.Component(log, "mq-kafka"),
		transport: transport, dialer: dialer, writers: map[string]*kafka.Writer{},
	}, nil
}

func kafkaSecurity(cfg config.KafkaConfig) (*tls.Config, sasl.Mechanism, error) {
	var tlsConfig *tls.Config
	if cfg.TLS.Enabled {
		minVersion := uint16(tls.VersionTLS12)
		if cfg.TLS.MinVersion == "1.3" {
			minVersion = tls.VersionTLS13
		}
		tlsConfig = &tls.Config{
			MinVersion: minVersion, ServerName: cfg.TLS.ServerName,
			InsecureSkipVerify: cfg.TLS.InsecureSkipVerify,
		}
		if cfg.TLS.CAFile != "" {
			data, err := os.ReadFile(cfg.TLS.CAFile)
			if err != nil {
				return nil, nil, fmt.Errorf("mq: read kafka CA: %w", err)
			}
			pool := x509.NewCertPool()
			if !pool.AppendCertsFromPEM(data) {
				return nil, nil, fmt.Errorf("mq: kafka CA %s contains no certificate", cfg.TLS.CAFile)
			}
			tlsConfig.RootCAs = pool
		}
		if cfg.TLS.CertFile != "" {
			reloader, err := tlsutil.New(cfg.TLS.CertFile, cfg.TLS.KeyFile, minVersion)
			if err != nil {
				return nil, nil, fmt.Errorf("mq: load kafka client certificate: %w", err)
			}
			tlsConfig = reloader.TLSConfig()
			tlsConfig.ServerName = cfg.TLS.ServerName
			tlsConfig.InsecureSkipVerify = cfg.TLS.InsecureSkipVerify
			if cfg.TLS.CAFile != "" {
				data, err := os.ReadFile(cfg.TLS.CAFile)
				if err != nil {
					return nil, nil, fmt.Errorf("mq: read kafka CA: %w", err)
				}
				pool := x509.NewCertPool()
				if !pool.AppendCertsFromPEM(data) {
					return nil, nil, fmt.Errorf("mq: kafka CA %s contains no certificate", cfg.TLS.CAFile)
				}
				tlsConfig.RootCAs = pool
			}
		}
	}
	var mechanism sasl.Mechanism
	switch strings.ToLower(cfg.SASL.Mechanism) {
	case "":
	case "plain":
		mechanism = plain.Mechanism{Username: cfg.SASL.Username, Password: cfg.SASL.Password}
	default:
		return nil, nil, fmt.Errorf("mq: unsupported kafka SASL mechanism %q", cfg.SASL.Mechanism)
	}
	return tlsConfig, mechanism, nil
}

// writer 获取（或创建）topic 对应的共享 writer。
func (b *KafkaBus) writer(topic string) *kafka.Writer {
	b.mu.Lock()
	defer b.mu.Unlock()
	if w, ok := b.writers[topic]; ok {
		return w
	}
	w := &kafka.Writer{
		Addr:         kafka.TCP(b.brokers...),
		Topic:        topic,
		Balancer:     &kafka.Hash{},
		BatchTimeout: 50 * time.Millisecond,
		BatchSize:    100,
		RequiredAcks: kafka.RequireOne,
		Transport:    b.transport,
	}
	b.writers[topic] = w
	return w
}

// Publish 发布消息（按 Key 分区）。
func (b *KafkaBus) Publish(ctx context.Context, msg Message) error {
	w := b.writer(msg.Topic)
	kmsg := kafka.Message{Key: msg.Key, Value: msg.Value}
	for k, v := range msg.Headers {
		kmsg.Headers = append(kmsg.Headers, kafka.Header{Key: k, Value: []byte(v)})
	}
	return w.WriteMessages(ctx, kmsg)
}

// WithMetrics 绑定 Kafka 指标。
func (b *KafkaBus) WithMetrics(m *metrics.Metrics) *KafkaBus {
	b.metrics = m
	return b
}

// WithBacklogLimit 设置健康检查的 Kafka backlog 上限；Max<0 表示不检查。
func (b *KafkaBus) WithBacklogLimit(topic, group string, max int64) *KafkaBus {
	if max < 0 {
		b.backlogLimit = nil
		return b
	}
	b.backlogLimit = &KafkaBacklogLimit{Topic: topic, Group: group, Max: max}
	return b
}

// Close 关闭全部共享 writer（App 停机时调用；mq.NewBusBusComponent 会托管）。
func (b *KafkaBus) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	defer b.transport.CloseIdleConnections()
	var firstErr error
	for topic, w := range b.writers {
		if err := w.Close(); err != nil && firstErr == nil {
			firstErr = fmt.Errorf("close writer %s: %w", topic, err)
		}
	}
	b.writers = map[string]*kafka.Writer{}
	return firstErr
}

// Subscribe 以消费组模式消费 topic；handler 成功后提交位移。
// concurrency 控制 reader 数量（kafka 组内再均衡）。
func (b *KafkaBus) Subscribe(ctx context.Context, opts SubscribeOptions, handler Handler) (func(), error) {
	concurrency := opts.Concurrency
	if concurrency < 1 {
		concurrency = 1
	}
	readers := make([]*kafka.Reader, 0, concurrency)
	for i := 0; i < concurrency; i++ {
		rc := kafka.ReaderConfig{
			Brokers:  b.brokers,
			GroupID:  opts.Group,
			Topic:    opts.Topic,
			MinBytes: 1,
			MaxBytes: 10e6,
			Dialer:   b.dialer,
		}
		if opts.Group == "" && opts.StartFromNewest {
			rc.StartOffset = kafka.LastOffset
		}
		r := kafka.NewReader(rc)
		readers = append(readers, r)
		go func(r *kafka.Reader) {
			for {
				m, err := r.FetchMessage(ctx)
				if err != nil {
					return // ctx 取消或致命错误
				}
				hmsg := Message{ID: fmt.Sprintf("%s:%d:%d", m.Topic, m.Partition, m.Offset), Topic: m.Topic, Key: m.Key, Value: m.Value}
				for _, h := range m.Headers {
					if hmsg.Headers == nil {
						hmsg.Headers = map[string]string{}
					}
					hmsg.Headers[h.Key] = string(h.Value)
				}
				if err := handler(ctx, hmsg); err == nil {
					if err := r.CommitMessages(ctx, m); err != nil {
						b.log.Error("commit failed", "topic", m.Topic, "err", err)
					}
				} else {
					b.log.Error("handler error", "topic", m.Topic, "err", err)
				}
			}
		}(r)
	}
	return func() {
		for _, r := range readers {
			_ = r.Close()
		}
	}, nil
}
