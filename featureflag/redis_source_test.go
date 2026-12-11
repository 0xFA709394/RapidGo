package featureflag

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/rapidgo/rapidgo/redisx"
)

func redisTestSource(t *testing.T, key, value string) (*Manager, *RedisSource, *miniredis.Miniredis) {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redisx.NewClient(redisx.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	if err := mr.Set(key, value); err != nil {
		t.Fatal(err)
	}
	manager := New()
	source, err := NewRedisSource(manager, rdb, key, 10*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	source.WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil)))
	return manager, source, mr
}

func TestRedisFeatureFlagSource(t *testing.T) {
	manager, source, mr := redisTestSource(t, "flags", `{"flags":[{"key":"new_checkout","enabled":true,"percentage":100}]}`)
	ctx := context.Background()
	if err := source.Start(ctx); err != nil {
		t.Fatal(err)
	}
	result, err := manager.Evaluate(ctx, "new_checkout", Target{})
	if err != nil || !result.Enabled {
		t.Fatalf("initial = %+v %v", result, err)
	}
	if err := mr.Set("flags", `{"flags":[{"key":"new_checkout","enabled":false}]}`); err != nil {
		t.Fatal(err)
	}
	if err := source.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	result, err = manager.Evaluate(ctx, "new_checkout", Target{})
	if err != nil || result.Enabled || result.Reason != ReasonDisabled {
		t.Fatalf("reload = %+v %v", result, err)
	}

	// 非法 JSON 保留旧配置。
	if err := mr.Set("flags", `{"flags":[`); err != nil {
		t.Fatal(err)
	}
	if err := source.Reload(ctx); err == nil {
		t.Fatal("invalid json should fail")
	}
	if _, err := manager.Evaluate(ctx, "new_checkout", Target{}); err != nil {
		t.Fatalf("old config lost: %v", err)
	}

	// 空数组清空开关。
	if err := mr.Set("flags", `{"flags":[]}`); err != nil {
		t.Fatal(err)
	}
	if err := source.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Evaluate(ctx, "new_checkout", Target{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cleared = %v", err)
	}
	if err := source.Start(ctx); err == nil {
		t.Fatal("double start should fail")
	}
	if err := source.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if err := source.Stop(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestRedisFeatureFlagSourcePolling(t *testing.T) {
	manager, source, mr := redisTestSource(t, "flags", `{"flags":[{"key":"rollout","enabled":false}]}`)
	ctx := context.Background()
	if err := source.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer source.Stop(ctx)
	if err := mr.Set("flags", `{"flags":[{"key":"rollout","enabled":true,"percentage":100}]}`); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if result, err := manager.Evaluate(ctx, "rollout", Target{}); err == nil && result.Enabled {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("polling did not reload flags")
}

func TestRedisFeatureFlagSourceValidation(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redisx.NewClient(redisx.Options{Addr: mr.Addr()})
	defer rdb.Close()
	if _, err := NewRedisSource(nil, rdb, "k", time.Second); err == nil {
		t.Fatal("nil manager should fail")
	}
	if _, err := NewRedisSource(New(), nil, "k", time.Second); err == nil {
		t.Fatal("nil redis should fail")
	}
	if _, err := NewRedisSource(New(), rdb, "", time.Second); err == nil {
		t.Fatal("empty key should fail")
	}
	source, _ := NewRedisSource(New(), rdb, "missing", time.Second)
	if err := source.Start(context.Background()); err == nil {
		t.Fatal("missing key should fail")
	}
}
