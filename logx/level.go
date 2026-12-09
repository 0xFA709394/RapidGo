package logx

import (
	"context"
	"log/slog"
)

// NewWithLevelController 创建可运行时调整级别的 Logger 和并发安全 LevelVar。
// 初始级别取 opts.Level，底层 Handler 保持 debug 以便后续动态降级/升级。
func NewWithLevelController(opts Options) (*slog.Logger, *slog.LevelVar) {
	initial := opts.Level
	opts.Level = "debug"
	return WithLevelController(New(opts), initial)
}

// WithLevelController 在现有 Logger 外增加动态级别控制，保留格式和输出。
// 原 Handler 必须允许 debug，才能随后续 LevelVar 降低输出级别。
func WithLevelController(logger *slog.Logger, initial string) (*slog.Logger, *slog.LevelVar) {
	level := &slog.LevelVar{}
	level.Set(parseLevel(initial))
	return slog.New(&levelHandler{handler: logger.Handler(), level: level}), level
}

type levelHandler struct {
	handler slog.Handler
	level   *slog.LevelVar
}

func (h *levelHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return level >= h.level.Level() && h.handler.Enabled(ctx, level)
}

func (h *levelHandler) Handle(ctx context.Context, record slog.Record) error {
	if record.Level < h.level.Level() {
		return nil
	}
	return h.handler.Handle(ctx, record)
}

func (h *levelHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &levelHandler{handler: h.handler.WithAttrs(attrs), level: h.level}
}

func (h *levelHandler) WithGroup(name string) slog.Handler {
	return &levelHandler{handler: h.handler.WithGroup(name), level: h.level}
}
