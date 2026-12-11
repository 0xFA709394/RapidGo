package mq

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/rapidgo/rapidgo/config"
	"github.com/rapidgo/rapidgo/logx"
	"github.com/rapidgo/rapidgo/metrics"
)

// Consumer 消费者组件：把某 topic 的消费包装为 rapidgo.Component，
// 交给 App 统一托管启停。
type Consumer struct {
	name    string
	opts    SubscribeOptions
	bus     Bus
	handler Handler
	log     *slog.Logger

	stop  func()
	errCh chan error

	stopOnce  sync.Once
	metrics   *metrics.Metrics
	handlerMu sync.Mutex
	started   bool
	stopping  bool
	active    sync.WaitGroup
}

// NewConsumer 创建消费者组件。
// name 同时作为默认消费组（kafka 场景建议显式指定 Group）。
func NewConsumer(bus Bus, name string, opts SubscribeOptions, handler Handler, log *slog.Logger) *Consumer {
	if opts.Group == "" {
		opts.Group = name
	}
	if opts.Concurrency < 1 {
		opts.Concurrency = 1
	}
	if log == nil {
		log = slog.Default()
	}
	return &Consumer{
		name:    name,
		opts:    opts,
		bus:     bus,
		handler: handler,
		log:     logx.Component(log, "consumer-"+name),
		errCh:   make(chan error, 1),
	}
}

// NewConsumerWithConfig 使用全局 MQ 配置创建消费者（并发度、默认消费组）。
func NewConsumerWithConfig(bus Bus, cfg config.MQ, name, topic string, handler Handler, log *slog.Logger) *Consumer {
	return NewConsumer(bus, name, SubscribeOptionsFromConfig(cfg, topic, name), handler, log)
}

// WithMetrics 设置消费指标（成功/失败计数与处理耗时）。
func (c *Consumer) WithMetrics(m *metrics.Metrics) *Consumer {
	c.metrics = m
	return c
}

// Name 组件名。
func (c *Consumer) Name() string { return "consumer-" + c.name }

// Start 开始消费（非阻塞）。
func (c *Consumer) Start(ctx context.Context) error {
	c.handlerMu.Lock()
	if c.stopping {
		c.handlerMu.Unlock()
		return fmt.Errorf("mq: consumer %s already stopped", c.name)
	}
	if c.started {
		c.handlerMu.Unlock()
		return fmt.Errorf("mq: consumer %s already started", c.name)
	}
	c.handlerMu.Unlock()
	ctx, cancel := context.WithCancel(ctx)
	trackedHandler := func(ctx context.Context, msg Message) error {
		c.handlerMu.Lock()
		if c.stopping {
			c.handlerMu.Unlock()
			return context.Canceled
		}
		c.active.Add(1)
		c.handlerMu.Unlock()
		defer c.active.Done()
		started := time.Now()
		err := c.handler(ctx, msg)
		result := "ok"
		if err != nil {
			result = "error"
		}
		c.metrics.RecordMQMessage(msg.Topic, result, time.Since(started))
		return err
	}
	stop, err := c.bus.Subscribe(ctx, c.opts, trackedHandler)
	if err != nil {
		cancel()
		return fmt.Errorf("mq: subscribe %s: %w", c.opts.Topic, err)
	}
	// ctx 取消时同时停掉底层订阅。
	go func() {
		<-ctx.Done()
		stop()
	}()
	c.handlerMu.Lock()
	c.stop = func() {
		stop()
		cancel()
	}
	c.started = true
	c.handlerMu.Unlock()
	c.log.Info("consuming", "topic", c.opts.Topic, "group", c.opts.Group, "concurrency", c.opts.Concurrency)
	return nil
}

// HealthCheck 检查消费者是否处于运行状态，并透传底层总线探活。
func (c *Consumer) HealthCheck(ctx context.Context) error {
	if c == nil {
		return fmt.Errorf("mq: nil consumer")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	c.handlerMu.Lock()
	started, stopping := c.started, c.stopping
	c.handlerMu.Unlock()
	if !started || stopping {
		return fmt.Errorf("mq: consumer %s not running", c.name)
	}
	if checker, ok := c.bus.(healthChecker); ok {
		return checker.HealthCheck(ctx)
	}
	return nil
}

// Stop 停止接收新消息并等待活跃 handler 完成，ctx 到期时返回错误。
func (c *Consumer) Stop(ctx context.Context) error {
	c.handlerMu.Lock()
	c.stopping = true
	c.started = false
	stop := c.stop
	c.handlerMu.Unlock()
	if stop != nil {
		c.stopOnce.Do(stop)
	}
	done := make(chan struct{})
	go func() {
		c.active.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
