package idempotency_test

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/rapidgo/rapidgo/redisx"

	"github.com/rapidgo/rapidgo/idempotency"
)

func TestStoreContract(t *testing.T) {
	mr := miniredis.RunT(t)
	redisStore, err := idempotency.NewRedisStore(redisx.NewClient(redisx.Options{Addr: mr.Addr()}))
	if err != nil {
		t.Fatal(err)
	}
	stores := map[string]idempotency.Store{"memory": idempotency.NewMemoryStore(), "redis": redisStore}
	for name, store := range stores {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			claimed, err := store.Claim(ctx, "key", "token-1", "fingerprint", time.Minute)
			if err != nil || !claimed {
				t.Fatalf("first Claim() = %v, %v", claimed, err)
			}
			claimed, err = store.Claim(ctx, "key", "token-2", "fingerprint", time.Minute)
			if err != nil || claimed {
				t.Fatalf("duplicate Claim() = %v, %v", claimed, err)
			}
			_, err = store.Claim(ctx, "key", "token-2", "different", time.Minute)
			if !errors.Is(err, idempotency.ErrConflict) {
				t.Fatalf("different fingerprint error = %v", err)
			}
			if _, ok, err := store.Load(ctx, "key"); err != nil || ok {
				t.Fatalf("Load() while processing = %v, %v", ok, err)
			}

			response := idempotency.Response{
				Status: http.StatusCreated,
				Header: http.Header{"Content-Type": []string{"application/json"}},
				Body:   []byte(`{"id":42}`),
			}
			ok, err := store.Complete(ctx, "key", "wrong-token", response, time.Minute)
			if err != nil || ok {
				t.Fatalf("Complete() with wrong token = %v, %v", ok, err)
			}
			ok, err = store.Complete(ctx, "key", "token-1", response, time.Minute)
			if err != nil || !ok {
				t.Fatalf("Complete() = %v, %v", ok, err)
			}
			got, ok, err := store.Load(ctx, "key")
			if err != nil || !ok {
				t.Fatalf("Load() = %v, %v", ok, err)
			}
			if got.Status != http.StatusCreated || string(got.Body) != `{"id":42}` || got.Header.Get("Content-Type") != "application/json" {
				t.Fatalf("loaded response = %#v", got)
			}
			got.Body[0] = 'x'
			again, _, _ := store.Load(ctx, "key")
			if string(again.Body) != `{"id":42}` {
				t.Fatal("stored response aliases caller memory")
			}

			if err := store.Release(ctx, "key", "token-1"); err != nil {
				t.Fatal(err)
			}
			if _, ok, _ := store.Load(ctx, "key"); !ok {
				t.Fatal("Release() deleted completed response")
			}
		})
	}
}

func TestReleaseAllowsRetry(t *testing.T) {
	for name, store := range map[string]idempotency.Store{
		"memory": idempotency.NewMemoryStore(),
		"redis":  newRedisStore(t),
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			claimed, _ := store.Claim(ctx, "retry", "token", "fingerprint", time.Minute)
			if !claimed {
				t.Fatal("claim failed")
			}
			if err := store.Release(ctx, "retry", "token"); err != nil {
				t.Fatal(err)
			}
			claimed, err := store.Claim(ctx, "retry", "new-token", "fingerprint", time.Minute)
			if err != nil || !claimed {
				t.Fatalf("Claim() after release = %v, %v", claimed, err)
			}
		})
	}
}

func TestRedisExpiredOwnerCannotComplete(t *testing.T) {
	mr := miniredis.RunT(t)
	store, err := idempotency.NewRedisStore(redisx.NewClient(redisx.Options{Addr: mr.Addr()}))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	claimed, err := store.Claim(ctx, "key", "old", "fingerprint", time.Second)
	if err != nil || !claimed {
		t.Fatal("initial claim failed")
	}
	mr.FastForward(2 * time.Second)
	claimed, err = store.Claim(ctx, "key", "new", "fingerprint", time.Minute)
	if err != nil || !claimed {
		t.Fatalf("claim after expiry = %v, %v", claimed, err)
	}
	ok, err := store.Complete(ctx, "key", "old", idempotency.Response{Status: 200}, time.Minute)
	if err != nil || ok {
		t.Fatalf("expired owner Complete() = %v, %v", ok, err)
	}
}

func newRedisStore(t *testing.T) idempotency.Store {
	t.Helper()
	mr := miniredis.RunT(t)
	store, err := idempotency.NewRedisStore(redisx.NewClient(redisx.Options{Addr: mr.Addr()}))
	if err != nil {
		t.Fatal(err)
	}
	return store
}
