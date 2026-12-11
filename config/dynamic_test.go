package config

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func writeConfig(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDynamicLoadReloadAndLevel(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	writeConfig(t, path, "app:\n  name: app-one\n  env: dev\nlog:\n  level: info\n")

	level := &slog.LevelVar{}
	d, err := NewDynamic(path, WithDynamicInterval(5*time.Millisecond), WithDynamicLogLevel(level), WithDynamicLogger(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))))
	if err != nil {
		t.Fatal(err)
	}
	if d.Path() != path || d.Get().App.Name != "app-one" || d.Get().Log.Level != "info" {
		t.Fatalf("initial = %+v", d.Get())
	}
	if level.Level() != slog.LevelInfo {
		t.Fatalf("level = %v", level.Level())
	}

	var calls atomic.Int32
	cancel := d.Subscribe(func(cfg *Config) { calls.Add(1) })
	defer cancel()
	if err := d.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer d.Stop(context.Background())

	writeConfig(t, path, "app:\n  name: app-two\n  env: dev\nlog:\n  level: debug\n")
	eventually(t, time.Second, func() bool { return d.Get().App.Name == "app-two" })
	if level.Level() != slog.LevelDebug {
		t.Fatalf("level = %v", level.Level())
	}
	if calls.Load() == 0 {
		t.Fatal("subscriber not called")
	}

	// 非法配置保留旧值。
	writeConfig(t, path, "app: [\n")
	time.Sleep(30 * time.Millisecond)
	if got := d.Get().App.Name; got != "app-two" {
		t.Fatalf("invalid reload changed config: %q", got)
	}

	writeConfig(t, path, "app:\n  name: app-three\n  env: dev\n")
	eventually(t, time.Second, func() bool { return d.Get().App.Name == "app-three" })
}

func TestDynamicEnvironmentOverride(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	writeConfig(t, path, "app:\n  name: from-file\n  env: dev\n")
	t.Setenv("RAPIDGO_APP_NAME", "from-env")
	d, err := NewDynamic(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := d.Get().App.Name; got != "from-env" {
		t.Fatalf("env override = %q", got)
	}
	t.Setenv("RAPIDGO_APP_NAME", "from-env-2")
	if err := d.Reload(); err != nil {
		t.Fatal(err)
	}
	if got := d.Get().App.Name; got != "from-env-2" {
		t.Fatalf("reload env = %q", got)
	}
}

func TestDynamicStrictProduction(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	writeConfig(t, path, "app:\n  name: prod-app\n  env: prod\n")
	if _, err := NewDynamic(path); err == nil {
		t.Fatal("production config without JWT secret should fail")
	}
	writeConfig(t, path, "app:\n  name: prod-app\n  env: prod\nhttp:\n  enabled: false\n")
	// HTTP 关闭后生产校验不再要求 JWT，但仍要求 app 名等；应通过。
	if _, err := NewDynamic(path); err != nil {
		t.Fatalf("valid prod config: %v", err)
	}
}

func TestDynamicErrorsAndLifecycle(t *testing.T) {
	if _, err := NewDynamic(""); err == nil {
		t.Fatal("empty path should fail")
	}
	if _, err := NewDynamic(filepath.Join(t.TempDir(), "missing.yaml")); err == nil {
		t.Fatal("missing file should fail")
	}
	bad := filepath.Join(t.TempDir(), "bad.yaml")
	writeConfig(t, bad, "app: [\n")
	if _, err := NewDynamic(bad); err == nil {
		t.Fatal("invalid yaml should fail")
	}

	path := filepath.Join(t.TempDir(), "config.yaml")
	writeConfig(t, path, "app:\n  name: app\n  env: dev\n")
	d, err := NewDynamic(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := d.Start(context.Background()); err == nil {
		t.Fatal("double start should fail")
	}
	if err := d.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := d.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}

	// Start 时文件已损坏 -> 启动失败，旧配置保留。
	d2, _ := NewDynamic(path)
	writeConfig(t, path, "app: [\n")
	if err := d2.Start(context.Background()); err == nil {
		t.Fatal("start with invalid file should fail")
	}
	if d2.Get() == nil {
		t.Fatal("old config should remain readable")
	}
}

func TestDynamicSubscriberPanicAndCancel(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	writeConfig(t, path, "app:\n  name: one\n  env: dev\n")
	d, _ := NewDynamic(path, WithDynamicLogger(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))))
	var calls atomic.Int32
	cancel := d.Subscribe(func(*Config) { panic("boom") })
	d.Subscribe(func(*Config) { calls.Add(1) })
	cancel()
	if err := d.Reload(); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Fatalf("second subscriber calls = %d", calls.Load())
	}
}

func TestDynamicConcurrentGetReload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	writeConfig(t, path, "app:\n  name: one\n  env: dev\n")
	d, err := NewDynamic(path)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				_ = d.Get().App.Name
			}
		}()
	}
	for i := 0; i < 20; i++ {
		if err := d.Reload(); err != nil {
			t.Fatal(err)
		}
	}
	wg.Wait()
}

func eventually(t *testing.T, timeout time.Duration, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("condition not met before timeout")
}
