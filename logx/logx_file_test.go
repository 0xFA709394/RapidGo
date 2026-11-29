package logx

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFileOutputWithRotation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	l := New(Options{Level: "info", Format: "json", Output: path, MaxSizeMB: 1, MaxBackups: 3})
	l.Info("hello file", "k", "v")

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"msg":"hello file"`) {
		t.Fatalf("log content missing: %s", string(data))
	}

	// 轮转参数传递（不触发实际轮转，仅验证 writer 建立）
	l2 := New(Options{Level: "info", Format: "console", Output: path, MaxSizeMB: 0, MaxBackups: 0})
	l2.Warn("second line")
	data2, _ := os.ReadFile(path)
	if !strings.Contains(string(data2), "second line") {
		t.Fatalf("second write missing: %s", string(data2))
	}
}
