package mq

import (
	"context"
	"fmt"
	"log/slog"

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

// Name 组件名。
func (c *Consumer) Name() string { return "consumer-" + c.name }

// Start 开始消费（非阻塞）。
func (c *Consumer) Start(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	stop, err := c.bus.Subscribe(ctx, c.opts, c.handler)
	if err != nil {
		cancel()
		return fmt.Errorf("mq: subscribe %s: %w", c.opts.Topic, err)
	}
	// ctx 取消时同时停掉底层订阅。
	go func() {
		<-ctx.Done()
		stop()
	}()
	c.stop = func() {
		stop()
		cancel()
	}
	c.log.Info("consuming", "topic", c.opts.Topic, "group", c.opts.Group, "concurrency", c.opts.Concurrency)
	return nil
}

// Stop 停止消费。
func (c *Consumer) Stop(_ context.Context) error {
	if c.stop != nil {
		c.stop()
	}
	return nil
}
