package mq_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/mq"
)

func TestMemoryBusQueueFullReturnsError(t *testing.T) {
	bus := mq.NewMemoryBus(nil)
	ctx := context.Background()
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	_, err := bus.Subscribe(ctx, mq.SubscribeOptions{Topic: "orders"}, func(context.Context, mq.Message) error {
		once.Do(func() { close(started) })
		<-release
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := bus.Publish(ctx, mq.Message{Topic: "orders", Value: []byte("first")}); err != nil {
		t.Fatal(err)
	}
	<-started
	for i := 0; i < 1024; i++ {
		if err := bus.Publish(ctx, mq.Message{Topic: "orders"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := bus.Publish(ctx, mq.Message{Topic: "orders"}); !errors.Is(err, mq.ErrSubscriberQueueFull) {
		t.Fatalf("full queue Publish() error = %v", err)
	}
	close(release)
}

func TestMemoryBusStopAndCloseAreIdempotent(t *testing.T) {
	bus := mq.NewMemoryBus(nil)
	var calls atomic.Int32
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stop, err := bus.Subscribe(ctx, mq.SubscribeOptions{Topic: "orders"}, func(context.Context, mq.Message) error {
		calls.Add(1)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	stop()
	stop()
	if err := bus.Publish(context.Background(), mq.Message{Topic: "orders"}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	if calls.Load() != 0 {
		t.Fatalf("calls after stop = %d", calls.Load())
	}
	if err := bus.Close(); err != nil {
		t.Fatal(err)
	}
	if err := bus.Close(); err != nil {
		t.Fatal(err)
	}
	if err := bus.Publish(context.Background(), mq.Message{Topic: "orders"}); err == nil {
		t.Fatal("expected closed bus error")
	}
	canceledCtx, cancelNow := context.WithCancel(context.Background())
	cancelNow()
	if err := bus.Publish(canceledCtx, mq.Message{Topic: "orders"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled Publish() error = %v", err)
	}
}
