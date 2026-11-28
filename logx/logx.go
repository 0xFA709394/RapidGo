// Package logx 提供基于标准库 log/slog 的结构化日志封装。
// 支持 console/json 两种输出格式、级别控制、组件级 logger 与请求上下文传递。
package logx

import (
	"context"
	"log/slog"
	"os"
	"strings"
	"time"
)

// Options 日志配置项，与 config.Log 对应。
type Options struct {
	// Level 日志级别：debug|info|warn|error，默认 info。
	Level string `yaml:"level"`
	// Format 输出格式：console（文本）| json，默认 console。
	Format string `yaml:"format"`
}

// New 创建根 logger，输出到 stdout。
func New(opts Options) *slog.Logger {
	if opts.Level == "" {
		opts.Level = "info"
	}
	if opts.Format == "" {
		opts.Format = "console"
	}
	hopts := &slog.HandlerOptions{
		Level:       parseLevel(opts.Level),
		ReplaceAttr: replaceAttr,
	}
	var h slog.Handler
	if opts.Format == "json" {
		h = slog.NewJSONHandler(os.Stdout, hopts)
	} else {
		h = slog.NewTextHandler(os.Stdout, hopts)
	}
	return slog.New(h)
}

func parseLevel(s string) slog.Level {
	switch strings.ToLower(s) {
	case "debug":
		return slog.LevelDebug
	case "warn", "warning":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

func replaceAttr(groups []string, a slog.Attr) slog.Attr {
	if len(groups) > 0 {
		return a
	}
	switch a.Key {
	case slog.TimeKey:
		a.Value = slog.StringValue(a.Value.Time().Format(time.DateTime))
	case slog.LevelKey:
		// 统一大写短级别（slog 默认已是 INFO/WARN 形式，这里仅去除尾随空格）
		a.Value = slog.StringValue(strings.TrimSpace(a.Value.String()))
	}
	return a
}

// Component 返回带组件名的子 logger。
func Component(logger *slog.Logger, name string) *slog.Logger {
	return logger.With("comp", name)
}

// ---- 请求上下文传递 ----

type ctxKey struct{}

// IntoContext 将 logger 存入 context（中间件在请求入口调用）。
func IntoContext(ctx context.Context, logger *slog.Logger) context.Context {
	return context.WithValue(ctx, ctxKey{}, logger)
}

// FromContext 从 context 取 logger；不存在时返回 slog.Default()。
func FromContext(ctx context.Context) *slog.Logger {
	if l, ok := ctx.Value(ctxKey{}).(*slog.Logger); ok && l != nil {
		return l
	}
	return slog.Default()
}
