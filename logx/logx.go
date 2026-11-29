// Package logx 提供基于标准库 log/slog 的结构化日志封装。
// 支持 console/json 两种输出格式、级别控制、文件输出与按大小/时间轮转
// （lumberjack）、组件级 logger 与请求上下文传递。
package logx

import (
	"context"
	"log/slog"
	"os"
	"strings"
	"time"

	"gopkg.in/natefinch/lumberjack.v2"
)

// Options 日志配置项，与 config.Log 对应。
type Options struct {
	// Level 日志级别：debug|info|warn|error，默认 info。
	Level string `yaml:"level"`
	// Format 输出格式：console（文本）| json，默认 console。
	Format string `yaml:"format"`
	// Output 输出目标：stdout（默认）或文件路径（自动按大小轮转）。
	Output string `yaml:"output"`
	// MaxSizeMB 单文件上限（MB），默认 100。
	MaxSizeMB int `yaml:"max_size_mb"`
	// MaxBackups 保留的历史文件数，默认 7。
	MaxBackups int `yaml:"max_backups"`
	// MaxAgeDays 历史文件保留天数，0=永久。
	MaxAgeDays int `yaml:"max_age_days"`
	// Compress 是否压缩历史文件。
	Compress bool `yaml:"compress"`
}

// New 创建根 logger；Output 为空或 "stdout" 时输出到标准输出。
func New(opts Options) *slog.Logger {
	if opts.Level == "" {
		opts.Level = "info"
	}
	if opts.Format == "" {
		opts.Format = "console"
	}

	var w *os.File
	if opts.Output == "" || opts.Output == "stdout" {
		w = os.Stdout
	} else {
		w = nil // 文件由 lumberjack 管理 writer
	}
	hopts := &slog.HandlerOptions{
		Level:       parseLevel(opts.Level),
		ReplaceAttr: replaceAttr,
	}

	var h slog.Handler
	if opts.Output != "" && opts.Output != "stdout" {
		lj := &lumberjack.Logger{
			Filename:   opts.Output,
			MaxSize:    maxValue(opts.MaxSizeMB, 100),
			MaxBackups: maxValue(opts.MaxBackups, 7),
			MaxAge:     opts.MaxAgeDays,
			Compress:   opts.Compress,
			LocalTime:  true,
		}
		h = newHandler(lj, opts.Format, hopts)
	} else {
		h = newHandler(w, opts.Format, hopts)
	}
	return slog.New(h)
}

func newHandler(w interface{ Write([]byte) (int, error) }, format string, hopts *slog.HandlerOptions) slog.Handler {
	if format == "json" {
		return slog.NewJSONHandler(w, hopts)
	}
	return slog.NewTextHandler(w, hopts)
}

func maxValue(v, def int) int {
	if v <= 0 {
		return def
	}
	return v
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
