package uploads

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/rapidgo/rapidgo/redisx"
)

func TestRedisSessionStore(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redisx.NewClient(redisx.Options{Addr: mr.Addr()})
	defer rdb.Close()
	store := NewRedisSessionStore(rdb, "test:")
	ctx := context.Background()
	session := Session{
		ID: "s1", Key: "uploads/a", Size: 10, ChunkSize: 4, TotalChunks: 3,
		Received: map[int]int64{0: 4}, CreatedAt: time.Now(), ExpiresAt: time.Now().Add(time.Minute),
	}
	if err := store.Create(ctx, session); err != nil {
		t.Fatal(err)
	}
	if err := store.Create(ctx, session); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("duplicate create = %v", err)
	}
	got, ok, err := store.Get(ctx, "s1")
	if err != nil || !ok || got.Received[0] != 4 || got.Key != "uploads/a" {
		t.Fatalf("get = %+v %v %v", got, ok, err)
	}
	got.Received[1] = 4
	if err := store.Update(ctx, got); err != nil {
		t.Fatal(err)
	}
	got, _, _ = store.Get(ctx, "s1")
	if len(got.Received) != 2 {
		t.Fatalf("received = %v", got.Received)
	}
	list, err := store.List(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("list = %+v %v", list, err)
	}

	mr.FastForward(2 * time.Minute)
	if _, ok, _ := store.Get(ctx, "s1"); ok {
		t.Fatal("expired session should be gone")
	}
	if list, _ := store.List(ctx); len(list) != 0 {
		t.Fatalf("list after expiry = %+v", list)
	}
	if err := store.Delete(ctx, "s1"); err != nil {
		t.Fatal(err)
	}
}

func TestRedisSessionStoreValidation(t *testing.T) {
	var store *RedisSessionStore
	if err := store.Create(context.Background(), Session{ID: "x", ExpiresAt: time.Now().Add(time.Minute)}); err == nil {
		t.Fatal("nil store should fail")
	}
	mr := miniredis.RunT(t)
	rdb := redisx.NewClient(redisx.Options{Addr: mr.Addr()})
	defer rdb.Close()
	store = NewRedisSessionStore(rdb, "")
	if err := store.Create(context.Background(), Session{ID: "x", ExpiresAt: time.Now().Add(-time.Second)}); err == nil {
		t.Fatal("expired session should fail")
	}
}
