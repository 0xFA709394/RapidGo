package cache_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/cache"
)

type cachedUser struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

func TestGetOrLoadCachesAndInvalidates(t *testing.T) {
	c := newTestCache(t)
	ctx := context.Background()
	var calls atomic.Int32
	loader := func(context.Context) (cachedUser, error) {
		calls.Add(1)
		return cachedUser{ID: 42, Name: "alice"}, nil
	}

	for i := 0; i < 2; i++ {
		user, err := cache.GetOrLoad(ctx, c, "user:42", time.Minute, loader)
		if err != nil || user.ID != 42 || user.Name != "alice" {
			t.Fatalf("GetOrLoad() = %#v, %v", user, err)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("loader calls = %d, want 1", calls.Load())
	}
	if err := c.Del(ctx, "user:42"); err != nil {
		t.Fatal(err)
	}
	if _, err := cache.GetOrLoad(ctx, c, "user:42", time.Minute, loader); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Fatalf("loader calls after delete = %d, want 2", calls.Load())
	}
}

func TestGetOrLoadCoalescesConcurrentMisses(t *testing.T) {
	c := newTestCache(t)
	ctx := context.Background()
	const goroutines = 20
	var calls atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	loader := func(context.Context) (cachedUser, error) {
		calls.Add(1)
		once.Do(func() { close(started) })
		<-release
		return cachedUser{ID: 42, Name: "alice"}, nil
	}

	errs := make(chan error, goroutines)
	var wg sync.WaitGroup
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			user, err := cache.GetOrLoad(ctx, c, "user:42", time.Minute, loader)
			if err == nil && user.ID != 42 {
				err = errors.New("unexpected user")
			}
			errs <- err
		}()
	}
	<-started
	time.Sleep(20 * time.Millisecond)
	close(release)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("loader calls = %d, want 1", calls.Load())
	}
}

func TestGetOrLoadDoesNotCacheLoaderError(t *testing.T) {
	c := newTestCache(t)
	ctx := context.Background()
	loadErr := errors.New("database unavailable")
	calls := 0
	loader := func(context.Context) (cachedUser, error) {
		calls++
		if calls == 1 {
			return cachedUser{}, loadErr
		}
		return cachedUser{ID: 42}, nil
	}
	if _, err := cache.GetOrLoad(ctx, c, "user:42", time.Minute, loader); !errors.Is(err, loadErr) {
		t.Fatalf("first error = %v", err)
	}
	user, err := cache.GetOrLoad(ctx, c, "user:42", time.Minute, loader)
	if err != nil || user.ID != 42 || calls != 2 {
		t.Fatalf("retry = %#v, %v, calls = %d", user, err, calls)
	}
}

func TestGetOrLoadWaiterCanCancelIndependently(t *testing.T) {
	c := newTestCache(t)
	started := make(chan struct{})
	release := make(chan struct{})
	loader := func(context.Context) (cachedUser, error) {
		close(started)
		<-release
		return cachedUser{ID: 42}, nil
	}
	firstDone := make(chan error, 1)
	go func() {
		_, err := cache.GetOrLoad(context.Background(), c, "user:42", time.Minute, loader)
		firstDone <- err
	}()
	<-started
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := cache.GetOrLoad(ctx, c, "user:42", time.Minute, loader); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("waiter error = %v", err)
	}
	close(release)
	if err := <-firstDone; err != nil {
		t.Fatalf("leader error = %v", err)
	}
}

func TestGetOrLoadCachesNullPointer(t *testing.T) {
	c := newTestCache(t)
	calls := 0
	loader := func(context.Context) (*cachedUser, error) {
		calls++
		return nil, nil
	}
	for i := 0; i < 2; i++ {
		user, err := cache.GetOrLoad(context.Background(), c, "user:missing", time.Minute, loader)
		if err != nil || user != nil {
			t.Fatalf("GetOrLoad() = %#v, %v", user, err)
		}
	}
	if calls != 1 {
		t.Fatalf("null loader calls = %d, want 1", calls)
	}
}

func TestGetOrLoadReleasesFlightAfterPanic(t *testing.T) {
	c := newTestCache(t)
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("expected loader panic")
			}
		}()
		_, _ = cache.GetOrLoad(context.Background(), c, "user:42", time.Minute, func(context.Context) (cachedUser, error) {
			panic("boom")
		})
	}()
	user, err := cache.GetOrLoad(context.Background(), c, "user:42", time.Minute, func(context.Context) (cachedUser, error) {
		return cachedUser{ID: 42}, nil
	})
	if err != nil || user.ID != 42 {
		t.Fatalf("load after panic = %#v, %v", user, err)
	}
}

func TestGetOrLoadValidatesArguments(t *testing.T) {
	loader := func(context.Context) (cachedUser, error) { return cachedUser{}, nil }
	if _, err := cache.GetOrLoad(context.Background(), nil, "key", time.Minute, loader); err == nil {
		t.Fatal("expected nil client error")
	}
	c := newTestCache(t)
	if _, err := cache.GetOrLoad[cachedUser](context.Background(), c, "key", time.Minute, nil); err == nil {
		t.Fatal("expected nil loader error")
	}
}

func TestGetOrLoadWithOptionsAppliesTTLJitter(t *testing.T) {
	c := newTestCache(t)
	const base = time.Minute
	const jitter = 10 * time.Second
	for i := 0; i < 8; i++ {
		key := fmt.Sprintf("user:%d", i)
		user, err := cache.GetOrLoadWithOptions(context.Background(), c, key,
			cache.LoadOptions{TTL: base, Jitter: jitter},
			func(context.Context) (cachedUser, error) { return cachedUser{ID: i}, nil })
		if err != nil || user.ID != i {
			t.Fatalf("GetOrLoadWithOptions() = %#v, %v", user, err)
		}
		ttl, err := c.Raw().PTTL(context.Background(), key).Result()
		if err != nil {
			t.Fatal(err)
		}
		if ttl < base || ttl > base+jitter {
			t.Fatalf("ttl = %s, want within [%s, %s]", ttl, base, base+jitter)
		}
	}
}

func TestGetOrLoadWithOptionsPreservesNoExpiration(t *testing.T) {
	c := newTestCache(t)
	_, err := cache.GetOrLoadWithOptions(context.Background(), c, "user:42",
		cache.LoadOptions{Jitter: time.Minute},
		func(context.Context) (cachedUser, error) { return cachedUser{ID: 42}, nil })
	if err != nil {
		t.Fatal(err)
	}
	ttl, err := c.Raw().PTTL(context.Background(), "user:42").Result()
	if err != nil {
		t.Fatal(err)
	}
	if ttl != -1 {
		t.Fatalf("ttl = %s, want no expiration", ttl)
	}
}

func TestGetOrLoadWithOptionsRejectsInvalidJitter(t *testing.T) {
	c := newTestCache(t)
	loader := func(context.Context) (cachedUser, error) {
		t.Fatal("loader must not run for invalid TTL options")
		return cachedUser{}, nil
	}
	for _, options := range []cache.LoadOptions{
		{TTL: time.Minute, Jitter: -time.Second},
		{TTL: time.Duration(1<<63 - 1), Jitter: time.Nanosecond},
	} {
		if _, err := cache.GetOrLoadWithOptions(context.Background(), c, "user:42", options, loader); err == nil {
			t.Fatalf("expected invalid options error for %#v", options)
		}
	}
}
