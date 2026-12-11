package mq

import (
	"context"

	"github.com/rapidgo/rapidgo/metrics"
)

// closer 可关闭的总线（memory/kafka 均实现）。
type closer interface {
	Close() error
}

// BusComponent 把总线生命周期纳入 App 托管：停机时关闭底层连接。
// 用法：app.Register(mq.NewBusComponent(bus))
type BusComponent struct {
	bus     Bus
	checks  []backlogCheck
	metrics *metrics.Metrics
}

type backlogCheck struct {
	topic string
	group string
	max   int64
}

type backlogChecker interface {
	Backlog(ctx context.Context, topic, group string) (int64, error)
}

// NewBusComponent 创建总线组件包装。
func NewBusComponent(bus Bus) *BusComponent {
	return &BusComponent{bus: bus}
}

// WithMetrics 绑定积压指标。
func (c *BusComponent) WithMetrics(m *metrics.Metrics) *BusComponent {
	c.metrics = m
	return c
}

// WithBacklogCheck 增加死信/积压健康阈值检查；底层 Bus 需实现 Backlog。
func (c *BusComponent) WithBacklogCheck(topic, group string, max int64) *BusComponent {
	if max >= 0 {
		c.checks = append(c.checks, backlogCheck{topic: topic, group: group, max: max})
	}
	return c
}

// Name 组件名。
func (c *BusComponent) Name() string { return "bus" }

// Start 无需初始化（惰性建连）。
func (c *BusComponent) Start(context.Context) error { return nil }

// Stop 关闭底层总线资源（kafka writer 连接池等）。
func (c *BusComponent) Stop(context.Context) error {
	if cl, ok := c.bus.(closer); ok {
		return cl.Close()
	}
	return nil
}
