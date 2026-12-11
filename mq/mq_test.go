package mq_test

import (
	"context"
	"errors"
	"github.com/rapidgo/rapidgo/config"
	"sync"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/mq"
)

func TestMemoryBusPublishSubscribe(t *testing.T) {
	bus := mq.NewMemoryBus(nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var mu sync.Mutex
	got := make([]string, 0, 3)
	_, err := bus.Subscribe(ctx, mq.SubscribeOptions{Topic: "t1"}, func(_ context.Context, m mq.Message) error {
		mu.Lock()
		got = append(got, string(m.Value))
		mu.Unlock()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	for i := 0; i < 3; i++ {
		if err := bus.Publish(ctx, mq.Message{Topic: "t1", Value: []byte{byte('a' + i)}}); err != nil {
			t.Fatal(err)
		}
	}

	deadline := time.After(2 * time.Second)
	for {
		mu.Lock()
		n := len(got)
		mu.Unlock()
		if n >= 3 {
			break
		}
		select {
		case <-deadline:
			t.Fatalf("expected 3 messages, got %d", n)
		default:
			time.Sleep(5 * time.Millisecond)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if got[0] != "a" || got[2] != "c" {
		t.Fatalf("order wrong: %v", got)
	}
}

func TestMemoryBusBroadcastToAllSubscribers(t *testing.T) {
	bus := mq.NewMemoryBus(nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var wg sync.WaitGroup
	wg.Add(2)
	for i := 0; i < 2; i++ {
		_, err := bus.Subscribe(ctx, mq.SubscribeOptions{Topic: "fan"}, func(_ context.Context, m mq.Message) error {
			wg.Done()
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := bus.Publish(ctx, mq.Message{Topic: "fan", Value: []byte("x")}); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("broadcast not received by all subscribers")
	}
}

func TestMemoryBusHandlerErrorDoesNotStop(t *testing.T) {
	bus := mq.NewMemoryBus(nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var mu sync.Mutex
	count := 0
	_, err := bus.Subscribe(ctx, mq.SubscribeOptions{Topic: "err"}, func(_ context.Context, m mq.Message) error {
		mu.Lock()
		count++
		mu.Unlock()
		return context.Canceled // 模拟失败
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = bus.Publish(ctx, mq.Message{Topic: "err", Value: []byte("1")})
	_ = bus.Publish(ctx, mq.Message{Topic: "err", Value: []byte("2")})
	time.Sleep(200 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if count != 2 {
		t.Fatalf("handler should keep consuming after errors, count=%d", count)
	}
}

func TestConsumerComponentLifecycle(t *testing.T) {
	bus := mq.NewMemoryBus(nil)
	ctx, cancel := context.WithCancel(context.Background())

	received := make(chan mq.Message, 1)
	c := mq.NewConsumer(bus, "order-consumer", mq.SubscribeOptions{Topic: "orders"}, func(_ context.Context, m mq.Message) error {
		received <- m
		return nil
	}, nil)
	if c.Name() != "consumer-order-consumer" {
		t.Fatalf("unexpected name: %s", c.Name())
	}
	if err := c.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if err := bus.Publish(ctx, mq.Message{Topic: "orders", Value: []byte("o1")}); err != nil {
		t.Fatal(err)
	}
	select {
	case m := <-received:
		if string(m.Value) != "o1" {
			t.Fatalf("unexpected: %s", m.Value)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("consumer did not receive message")
	}
	if err := c.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	cancel()
}

func TestNewBusMessageSizeLimit(t *testing.T) {
	bus, err := mq.NewBus(config.MQ{Driver: "memory", MaxMessageBytes: 10}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = mq.NewBusComponent(bus).Stop(context.Background()) })
	if err := bus.Publish(context.Background(), mq.Message{Topic: "t", Value: []byte("1234567890")}); !errors.Is(err, mq.ErrMessageTooLarge) {
		t.Fatalf("oversized publish = %v", err)
	}
	if err := bus.Publish(context.Background(), mq.Message{Topic: "t", Value: []byte("123456789")}); err != nil {
		t.Fatalf("allowed publish = %v", err)
	}
}
