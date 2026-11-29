package rapidgo

import (
	"context"
	"fmt"
)

// FuncComponent 用函数快速构造组件，适用于纯启停逻辑（如 tracing 关闭、
// 资源初始化），避免为简单场景定义结构体。
type FuncComponent struct {
	name    string
	startFn func(ctx context.Context) error
	stopFn  func(ctx context.Context) error
}

// NewFuncComponent 创建函数式组件；name 非空，start/stop 可为 nil。
func NewFuncComponent(name string, start, stop func(ctx context.Context) error) *FuncComponent {
	if name == "" {
		name = "func-component"
	}
	return &FuncComponent{name: name, startFn: start, stopFn: stop}
}

// Name 组件名。
func (f *FuncComponent) Name() string { return f.name }

// Start 执行启动函数。
func (f *FuncComponent) Start(ctx context.Context) error {
	if f.startFn == nil {
		return nil
	}
	if err := f.startFn(ctx); err != nil {
		return fmt.Errorf("component %s start: %w", f.name, err)
	}
	return nil
}

// Stop 执行停止函数。
func (f *FuncComponent) Stop(ctx context.Context) error {
	if f.stopFn == nil {
		return nil
	}
	return f.stopFn(ctx)
}
