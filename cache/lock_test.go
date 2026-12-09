package cache_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"

	"github.com/rapidgo/rapidgo/cache"
	"github.com/rapidgo/rapidgo/config"
)

func TestRedisLockerLifecycle(t *testing.T) {
	mr := miniredis.RunT(t)
	client, err := cache.Open(config.Redis{Enabled: true, Addr: mr.Addr()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	locker := &cache.RedisLocker{Client: client}
	ctx := context.Background()
	release, ok, err := locker.Acquire(ctx, "job", time.Second)
	if err != nil || !ok {
		t.Fatalf("Acquire() = %v, %v", ok, err)
	}
	if _, ok, _ := locker.Acquire(ctx, "job", time.Second); ok {
		t.Fatal("second lock should fail while held")
	}
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			release()
		}()
	}
	wg.Wait()
	release2, ok, err := locker.Acquire(ctx, "job", time.Second)
	if err != nil || !ok {
		t.Fatalf("Acquire() after release = %v, %v", ok, err)
	}
	release2()
	mr.FastForward(2 * time.Second)
	release3, ok, err := locker.Acquire(ctx, "job", time.Second)
	if err != nil || !ok {
		t.Fatalf("Acquire() after expiry = %v, %v", ok, err)
	}
	release3()
}

func TestRedisLockerValidatesInput(t *testing.T) {
	client := newTestCache(t)
	locker := &cache.RedisLocker{Client: client}
	if _, _, err := locker.Acquire(context.Background(), "", time.Second); err == nil {
		t.Fatal("expected empty name error")
	}
	if _, _, err := locker.Acquire(context.Background(), "job", 0); err == nil {
		t.Fatal("expected TTL error")
	}
	if _, _, err := (&cache.RedisLocker{}).Acquire(context.Background(), "job", time.Second); err == nil {
		t.Fatal("expected nil client error")
	}
}

func TestRedisLockerRenew(t *testing.T) {
	mr := miniredis.RunT(t)
	client, err := cache.Open(config.Redis{Enabled: true, Addr: mr.Addr()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	locker := &cache.RedisLocker{Client: client}
	ctx := context.Background()
	lease, ok, err := locker.AcquireLease(ctx, "long-job", 50*time.Millisecond)
	if err != nil || !ok {
		t.Fatalf("AcquireLease() = %v, %v", ok, err)
	}
	mr.FastForward(30 * time.Millisecond)
	if err := locker.Renew(ctx, "long-job", time.Second); err != nil {
		t.Fatalf("Renew() = %v", err)
	}
	mr.FastForward(100 * time.Millisecond)
	if _, ok, err := locker.Acquire(ctx, "long-job", time.Second); err != nil || ok {
		t.Fatalf("renewed lock second Acquire() = %v, %v", ok, err)
	}
	lease.Release()
	if err := locker.Renew(ctx, "long-job", time.Second); !errors.Is(err, cache.ErrLockNotHeld) {
		t.Fatalf("Renew() after release = %v", err)
	}

	replacement, ok, err := locker.AcquireLease(ctx, "long-job", time.Second)
	if err != nil || !ok {
		t.Fatalf("replacement AcquireLease() = %v, %v", ok, err)
	}
	if err := lease.Renew(ctx, time.Second); !errors.Is(err, cache.ErrLockNotHeld) {
		t.Fatalf("old lease Renew() = %v", err)
	}
	lease.Release()
	if err := replacement.Renew(ctx, time.Second); err != nil {
		t.Fatalf("replacement should survive old release: %v", err)
	}
	replacement.Release()
	if err := replacement.Renew(ctx, time.Microsecond); err == nil {
		t.Fatal("expected sub-millisecond TTL error")
	}
}
