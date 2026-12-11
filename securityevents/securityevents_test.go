package securityevents

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/httpx/middleware"
)

type collectStore struct {
	mu     sync.Mutex
	events []middleware.SecurityEvent
	fail   int
	calls  int
}

func (s *collectStore) Write(_ context.Context, events []middleware.SecurityEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if s.fail > 0 {
		s.fail--
		return errors.New("boom")
	}
	s.events = append(s.events, events...)
	return nil
}

func TestSinkFlushes(t *testing.T) {
	store := &collectStore{}
	sink, err := NewSink(store, Options{BatchSize: 2, FlushInterval: time.Hour, MaxRetries: 1, RetryBackoff: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if err := sink.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	handler := sink.Handler()
	handler(context.Background(), middleware.SecurityEvent{Reason: "forbidden"})
	handler(context.Background(), middleware.SecurityEvent{Reason: "rate_limited"})
	if err := sink.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if len(store.events) != 2 || store.calls < 1 {
		t.Fatalf("events=%d calls=%d", len(store.events), store.calls)
	}
}

func TestSinkDropsWhenQueueFull(t *testing.T) {
	store := &collectStore{}
	sink, err := NewSink(store, Options{QueueSize: 1})
	if err != nil {
		t.Fatal(err)
	}
	handler := sink.Handler()
	handler(context.Background(), middleware.SecurityEvent{Reason: "forbidden"})
	handler(context.Background(), middleware.SecurityEvent{Reason: "forbidden"})
	if sink.Dropped() != 1 {
		t.Fatalf("dropped = %d", sink.Dropped())
	}
	if err := sink.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestSinkLifecycleErrors(t *testing.T) {
	if _, err := NewSink(nil, Options{}); err == nil {
		t.Fatal("nil store should fail")
	}
	store := &collectStore{}
	sink, err := NewSink(store, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := sink.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := sink.Start(context.Background()); err == nil {
		t.Fatal("double start should fail")
	}
	if err := sink.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := sink.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestSinkRetriesBeforeShutdown(t *testing.T) {
	store := &collectStore{fail: 1}
	sink, err := NewSink(store, Options{BatchSize: 1, FlushInterval: time.Hour, MaxRetries: 1, RetryBackoff: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if err := sink.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	sink.Handler()(context.Background(), middleware.SecurityEvent{Reason: "forbidden"})
	deadline := time.Now().Add(time.Second)
	for {
		store.mu.Lock()
		calls := store.calls
		events := len(store.events)
		store.mu.Unlock()
		if calls >= 2 && events == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("retry did not complete: calls=%d events=%d", calls, events)
		}
		time.Sleep(time.Millisecond)
	}
	if err := sink.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
}
