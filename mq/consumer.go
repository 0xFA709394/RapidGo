package mq

import (
	"context"
	"fmt"
	"log/slog"
	"sync"

	"github.com/rapidgo/rapidgo/config"
	"github.com/rapidgo/rapidgo/logx"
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
	handlerMu sync.Mutex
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

// Name 组件名。
func (c *Consumer) Name() string { return "consumer-" + c.name }

// Start 开始消费（非阻塞）。
func (c *Consumer) Start(ctx context.Context) error {
	c.handlerMu.Lock()
	if c.stopping {
		c.handlerMu.Unlock()
		return fmt.Errorf("mq: consumer %s already stopped", c.name)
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
		return c.handler(ctx, msg)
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
	c.handlerMu.Unlock()
	c.log.Info("consuming", "topic", c.opts.Topic, "group", c.opts.Group, "concurrency", c.opts.Concurrency)
	return nil
}

// Stop 停止接收新消息并等待活跃 handler 完成，ctx 到期时返回错误。
func (c *Consumer) Stop(ctx context.Context) error {
	c.handlerMu.Lock()
	c.stopping = true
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
