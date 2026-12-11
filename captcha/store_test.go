package captcha

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/rapidgo/rapidgo/redisx"
)

func TestMemoryStore(t *testing.T) {
	s := NewMemoryStore(10)
	ctx := context.Background()
	if err := s.Set(ctx, "id", "answer", time.Minute); err != nil {
		t.Fatal(err)
	}
	if got := s.Len(); got != 1 {
		t.Fatalf("len = %d", got)
	}
	answer, ok, err := s.Take(ctx, "id")
	if err != nil || !ok || answer != "answer" {
		t.Fatalf("take = %q %v %v", answer, ok, err)
	}
	if _, ok, _ := s.Take(ctx, "id"); ok {
		t.Fatal("second take should miss")
	}
	if s.Len() != 0 {
		t.Fatalf("len after take = %d", s.Len())
	}
}

func TestMemoryStoreExpiry(t *testing.T) {
	s := NewMemoryStore(10)
	ctx := context.Background()
	if err := s.Set(ctx, "id", "answer", 10*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	if _, ok, _ := s.Take(ctx, "id"); ok {
		t.Fatal("expired entry should miss")
	}
}

func TestMemoryStoreValidationAndCancel(t *testing.T) {
	s := NewMemoryStore(10)
	ctx := context.Background()
	if err := s.Set(ctx, "", "x", time.Minute); err == nil {
		t.Fatal("empty id should fail")
	}
	if err := s.Set(ctx, "id", "", time.Minute); err == nil {
		t.Fatal("empty answer should fail")
	}
	if err := s.Set(ctx, "id", "x", 0); err == nil {
		t.Fatal("zero ttl should fail")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := s.Set(canceled, "id", "x", time.Minute); !errors.Is(err, context.Canceled) {
		t.Fatalf("set canceled = %v", err)
	}
	if _, _, err := s.Take(canceled, "id"); !errors.Is(err, context.Canceled) {
		t.Fatalf("take canceled = %v", err)
	}
}

func TestMemoryStoreCapacity(t *testing.T) {
	s := NewMemoryStore(2)
	ctx := context.Background()
	for i := 0; i < 5; i++ {
		if err := s.Set(ctx, string(rune('a'+i)), "x", time.Minute); err != nil {
			t.Fatal(err)
		}
	}
	if got := s.Len(); got > 2 {
		t.Fatalf("capacity exceeded: %d", got)
	}
}

func TestRedisStore(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redisx.NewClient(redisx.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	s := NewRedisStore(rdb, "cap:")
	ctx := context.Background()

	if err := s.Set(ctx, "id", "answer", time.Minute); err != nil {
		t.Fatal(err)
	}
	if !mr.Exists("cap:id") {
		t.Fatal("redis key missing")
	}
	answer, ok, err := s.Take(ctx, "id")
	if err != nil || !ok || answer != "answer" {
		t.Fatalf("take = %q %v %v", answer, ok, err)
	}
	if mr.Exists("cap:id") {
		t.Fatal("key should be deleted after take")
	}
	if _, ok, _ := s.Take(ctx, "id"); ok {
		t.Fatal("second take should miss")
	}

	if err := s.Set(ctx, "ttl", "answer", time.Second); err != nil {
		t.Fatal(err)
	}
	mr.FastForward(2 * time.Second)
	if _, ok, _ := s.Take(ctx, "ttl"); ok {
		t.Fatal("expired redis entry should miss")
	}
}

func TestRedisStoreErrors(t *testing.T) {
	var s *RedisStore
	if err := s.Set(context.Background(), "id", "x", time.Minute); err == nil {
		t.Fatal("nil store should fail")
	}
	if _, _, err := s.Take(context.Background(), "id"); err == nil {
		t.Fatal("nil store take should fail")
	}
	if s := NewRedisStore(nil, ""); s.Set(context.Background(), "id", "x", time.Minute) == nil {
		t.Fatal("nil client should fail")
	}
}
