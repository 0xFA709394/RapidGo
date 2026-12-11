package mq_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/rapidgo/rapidgo/redisx"

	"github.com/rapidgo/rapidgo/idempotency"
	"github.com/rapidgo/rapidgo/mq"
)

func TestIdempotentHandlerSkipsCompletedEvent(t *testing.T) {
	var calls atomic.Int32
	handler, err := mq.NewIdempotentHandler(func(context.Context, mq.Message) error {
		calls.Add(1)
		return nil
	}, idempotency.NewMemoryStore(), mq.IdempotencyOptions{Namespace: "billing"})
	if err != nil {
		t.Fatal(err)
	}
	message := mq.Message{Topic: "orders", Value: []byte("payload"), Headers: map[string]string{mq.HeaderEventID: "event-42"}}
	for i := 0; i < 3; i++ {
		if err := handler(context.Background(), message); err != nil {
			t.Fatal(err)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("handler calls = %d, want 1", calls.Load())
	}
}

func TestIdempotentHandlerReleasesFailure(t *testing.T) {
	calls := 0
	handler, _ := mq.NewIdempotentHandler(func(context.Context, mq.Message) error {
		calls++
		if calls == 1 {
			return errors.New("temporary")
		}
		return nil
	}, idempotency.NewMemoryStore(), mq.IdempotencyOptions{Namespace: "billing"})
	message := mq.Message{Topic: "orders", Headers: map[string]string{mq.HeaderEventID: "event-42"}}
	if err := handler(context.Background(), message); err == nil {
		t.Fatal("expected first failure")
	}
	if err := handler(context.Background(), message); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("handler calls = %d, want 2", calls)
	}
}

func TestIdempotentHandlerMergesConcurrentEvents(t *testing.T) {
	var calls atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	handler, _ := mq.NewIdempotentHandler(func(context.Context, mq.Message) error {
		if calls.Add(1) == 1 {
			close(started)
		}
		<-release
		return nil
	}, idempotency.NewMemoryStore(), mq.IdempotencyOptions{Namespace: "billing", WaitInterval: time.Millisecond})
	message := mq.Message{Topic: "orders", Headers: map[string]string{mq.HeaderEventID: "event-42"}}
	const count = 10
	errs := make(chan error, count)
	var wg sync.WaitGroup
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- handler(context.Background(), message)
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
		t.Fatalf("concurrent calls = %d, want 1", calls.Load())
	}
}

func TestIdempotentHandlerSeparatesNamespaces(t *testing.T) {
	var calls atomic.Int32
	store := idempotency.NewMemoryStore()
	newHandler := func(namespace string) mq.Handler {
		handler, _ := mq.NewIdempotentHandler(func(context.Context, mq.Message) error {
			calls.Add(1)
			return nil
		}, store, mq.IdempotencyOptions{Namespace: namespace})
		return handler
	}
	message := mq.Message{Topic: "orders", Headers: map[string]string{mq.HeaderEventID: "event-42"}}
	if err := newHandler("billing")(context.Background(), message); err != nil {
		t.Fatal(err)
	}
	if err := newHandler("analytics")(context.Background(), message); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Fatalf("calls = %d, want 2", calls.Load())
	}
}

func TestIdempotentHandlerWithRedis(t *testing.T) {
	mr := miniredis.RunT(t)
	store, err := idempotency.NewRedisStore(redisx.NewClient(redisx.Options{Addr: mr.Addr()}))
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	handler, err := mq.NewIdempotentHandler(func(context.Context, mq.Message) error {
		calls.Add(1)
		return nil
	}, store, mq.IdempotencyOptions{Namespace: "billing"})
	if err != nil {
		t.Fatal(err)
	}
	message := mq.Message{Topic: "orders", Headers: map[string]string{mq.HeaderEventID: "event-42"}}
	for i := 0; i < 2; i++ {
		if err := handler(context.Background(), message); err != nil {
			t.Fatal(err)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("Redis handler calls = %d", calls.Load())
	}
}

func TestIdempotentHandlerRequiresEventID(t *testing.T) {
	calls := 0
	handler, err := mq.NewIdempotentHandler(func(context.Context, mq.Message) error {
		calls++
		return nil
	}, idempotency.NewMemoryStore(), mq.IdempotencyOptions{Namespace: "billing"})
	if err != nil {
		t.Fatal(err)
	}
	if err := handler(context.Background(), mq.Message{Topic: "orders"}); !errors.Is(err, mq.ErrEventIDRequired) || calls != 0 {
		t.Fatalf("missing ID error = %v, calls = %d", err, calls)
	}
	if _, err := mq.NewIdempotentHandler(func(context.Context, mq.Message) error { return nil },
		idempotency.NewMemoryStore(), mq.IdempotencyOptions{}); err == nil {
		t.Fatal("expected namespace error")
	}
}
