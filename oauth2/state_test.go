package oauth2

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/rapidgo/rapidgo/redisx"
)

func TestMemoryStateStore(t *testing.T) {
	s := NewMemoryStateStore(10)
	ctx := context.Background()
	state := State{ID: "id", Verifier: "v", ReturnURL: "/x", ExpiresAt: time.Now().Add(time.Minute)}
	if err := s.Save(ctx, state); err != nil {
		t.Fatal(err)
	}
	if s.Len() != 1 {
		t.Fatalf("len = %d", s.Len())
	}
	got, ok, err := s.Take(ctx, "id")
	if err != nil || !ok || got.Verifier != "v" || got.ReturnURL != "/x" {
		t.Fatalf("take = %+v %v %v", got, ok, err)
	}
	if _, ok, _ := s.Take(ctx, "id"); ok {
		t.Fatal("second take should miss")
	}
}

func TestMemoryStateStoreExpiryAndCancel(t *testing.T) {
	s := NewMemoryStateStore(10)
	ctx := context.Background()
	if err := s.Save(ctx, State{ID: "past", ExpiresAt: time.Now().Add(-time.Second)}); err == nil {
		t.Fatal("expired state should fail save")
	}
	if err := s.Save(ctx, State{ID: "  ", ExpiresAt: time.Now().Add(time.Minute)}); err == nil {
		t.Fatal("empty id should fail")
	}
	if err := s.Save(ctx, State{ID: "short", ExpiresAt: time.Now().Add(10 * time.Millisecond)}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	if _, ok, _ := s.Take(ctx, "short"); ok {
		t.Fatal("expired state should miss")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := s.Save(canceled, State{ID: "x", ExpiresAt: time.Now().Add(time.Minute)}); !errors.Is(err, context.Canceled) {
		t.Fatalf("save canceled = %v", err)
	}
	if _, _, err := s.Take(canceled, "x"); !errors.Is(err, context.Canceled) {
		t.Fatalf("take canceled = %v", err)
	}
}

func TestMemoryStateStoreCapacity(t *testing.T) {
	s := NewMemoryStateStore(2)
	ctx := context.Background()
	for i := 0; i < 5; i++ {
		if err := s.Save(ctx, State{ID: string(rune('a' + i)), ExpiresAt: time.Now().Add(time.Minute)}); err != nil {
			t.Fatal(err)
		}
	}
	if s.Len() > 2 {
		t.Fatalf("capacity = %d", s.Len())
	}
}

func TestRedisStateStore(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redisx.NewClient(redisx.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	s := NewRedisStateStore(rdb, "st:")
	ctx := context.Background()
	state := State{ID: "id", Verifier: "v", Nonce: "n", ReturnURL: "/x", ExpiresAt: time.Now().Add(time.Minute)}
	if err := s.Save(ctx, state); err != nil {
		t.Fatal(err)
	}
	if !mr.Exists("st:id") {
		t.Fatal("redis key missing")
	}
	got, ok, err := s.Take(ctx, "id")
	if err != nil || !ok || got.Verifier != "v" || got.Nonce != "n" {
		t.Fatalf("take = %+v %v %v", got, ok, err)
	}
	if mr.Exists("st:id") {
		t.Fatal("key should be deleted")
	}
	if _, ok, _ := s.Take(ctx, "id"); ok {
		t.Fatal("second take should miss")
	}

	if err := s.Save(ctx, State{ID: "ttl", ExpiresAt: time.Now().Add(time.Second)}); err != nil {
		t.Fatal(err)
	}
	mr.FastForward(2 * time.Second)
	if _, ok, _ := s.Take(ctx, "ttl"); ok {
		t.Fatal("expired redis state should miss")
	}
}

func TestRedisStateStoreErrors(t *testing.T) {
	var s *RedisStateStore
	if err := s.Save(context.Background(), State{ID: "x", ExpiresAt: time.Now().Add(time.Minute)}); err == nil {
		t.Fatal("nil store should fail")
	}
	if _, _, err := s.Take(context.Background(), "x"); err == nil {
		t.Fatal("nil store take should fail")
	}
	s = NewRedisStateStore(nil, "")
	if err := s.Save(context.Background(), State{ID: "x", ExpiresAt: time.Now().Add(time.Minute)}); err == nil {
		t.Fatal("nil client should fail")
	}
	if err := NewRedisStateStore(nil, "").Save(context.Background(), State{ID: "x", ExpiresAt: time.Now().Add(-time.Second)}); err == nil {
		t.Fatal("expired state should fail")
	}
}

type failingStateStore struct{}

func (failingStateStore) Save(context.Context, State) error { return errors.New("boom") }
func (failingStateStore) Take(context.Context, string) (State, bool, error) {
	return State{}, false, nil
}

func TestAuthCodeURLStoreError(t *testing.T) {
	c, err := New(Config{
		ClientID: "c", ClientSecret: "s",
		AuthURL: "https://p/auth", TokenURL: "https://p/token",
		RedirectURL: "https://app/cb", StateStore: failingStateStore{},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.AuthCodeURL(context.Background(), AuthOptions{}); err == nil {
		t.Fatal("store failure should propagate")
	}
}
