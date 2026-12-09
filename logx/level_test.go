package logx_test

import (
	"bytes"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/rapidgo/rapidgo/logx"
)

func TestWithLevelController(t *testing.T) {
	var buffer bytes.Buffer
	logger, level := logx.WithLevelController(slog.New(slog.NewJSONHandler(&buffer, &slog.HandlerOptions{Level: slog.LevelDebug})), "info")
	logger.Debug("initial debug")
	if buffer.Len() != 0 {
		t.Fatal("initial debug should be filtered")
	}
	logger.Info("visible info")
	if !strings.Contains(buffer.String(), "visible info") {
		t.Fatalf("info log = %s", buffer.String())
	}
	level.Set(slog.LevelDebug)
	logger.WithGroup("group").With("key", "value").Debug("enabled debug")
	if !strings.Contains(buffer.String(), "enabled debug") || !strings.Contains(buffer.String(), "group") {
		t.Fatalf("dynamic debug = %s", buffer.String())
	}
	level.Set(slog.LevelError)
	buffer.Reset()
	logger.Warn("hidden warn")
	if buffer.Len() != 0 {
		t.Fatal("warn should be filtered at error")
	}
}

func TestLevelControllerConcurrentUse(t *testing.T) {
	var buffer bytes.Buffer
	logger, level := logx.WithLevelController(slog.New(slog.NewJSONHandler(&buffer, &slog.HandlerOptions{Level: slog.LevelDebug})), "info")
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			level.Set(slog.LevelDebug)
			level.Set(slog.LevelInfo)
		}()
		go func() {
			defer wg.Done()
			logger.Info("concurrent")
		}()
	}
	wg.Wait()
}

func TestNewWithLevelController(t *testing.T) {
	logger, level := logx.NewWithLevelController(logx.Options{
		Level: "error", Format: "json", Output: filepath.Join(t.TempDir(), "app.log"),
	})
	if logger == nil || level == nil || level.Level() != slog.LevelError {
		t.Fatalf("controller = %#v, level = %v", logger, level.Level())
	}
}
