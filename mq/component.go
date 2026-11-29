package mq

import (
	"context"
)

// closer 可关闭的总线（memory/kafka 均实现）。
type closer interface {
	Close() error
}

// BusComponent 把总线生命周期纳入 App 托管：停机时关闭底层连接。
// 用法：app.Register(mq.NewBusComponent(bus))
type BusComponent struct {
	bus Bus
}

// NewBusComponent 创建总线组件包装。
func NewBusComponent(bus Bus) *BusComponent {
	return &BusComponent{bus: bus}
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
