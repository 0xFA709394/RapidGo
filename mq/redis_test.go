package mq

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/rapidgo/rapidgo/redisx"
)

func redisTestBus(t *testing.T, opts RedisBusOptions) (*RedisBus, *miniredis.Miniredis) {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redisx.NewClient(redisx.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	bus, err := NewRedisBus(rdb, opts, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bus.Close() })
	return bus, mr
}

func TestRedisBroadcast(t *testing.T) {
	bus, _ := redisTestBus(t, RedisBusOptions{StartFromNewest: false, Block: 20 * time.Millisecond})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	first := make(chan Message, 1)
	second := make(chan Message, 1)
	stop1, err := bus.Subscribe(ctx, SubscribeOptions{Topic: "news"}, func(_ context.Context, msg Message) error {
		first <- msg
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer stop1()
	stop2, err := bus.Subscribe(ctx, SubscribeOptions{Topic: "news"}, func(_ context.Context, msg Message) error {
		second <- msg
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer stop2()
	if err := bus.Publish(context.Background(), Message{Topic: "news", Key: []byte("k"), Value: []byte("hello"), Headers: map[string]string{"x": "1"}}); err != nil {
		t.Fatal(err)
	}
	for name, ch := range map[string]chan Message{"first": first, "second": second} {
		select {
		case msg := <-ch:
			if string(msg.Value) != "hello" || string(msg.Key) != "k" || msg.Headers["x"] != "1" || msg.ID == "" {
				t.Fatalf("%s message = %+v", name, msg)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("%s did not receive message", name)
		}
	}
}

func TestRedisGroupConcurrent(t *testing.T) {
	bus, _ := redisTestBus(t, RedisBusOptions{StartFromNewest: false, Block: 20 * time.Millisecond, ClaimIdle: 10 * time.Millisecond})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var count atomic.Int32
	handler := func(_ context.Context, msg Message) error {
		count.Add(1)
		return nil
	}
	stop1, err := bus.Subscribe(ctx, SubscribeOptions{Topic: "orders", Group: "workers", Concurrency: 2}, handler)
	if err != nil {
		t.Fatal(err)
	}
	defer stop1()
	stop2, err := bus.Subscribe(ctx, SubscribeOptions{Topic: "orders", Group: "workers", Concurrency: 2}, handler)
	if err != nil {
		t.Fatal(err)
	}
	defer stop2()
	for i := 0; i < 10; i++ {
		if err := bus.Publish(context.Background(), Message{Topic: "orders", Value: []byte("m")}); err != nil {
			t.Fatal(err)
		}
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && count.Load() < 10 {
		time.Sleep(10 * time.Millisecond)
	}
	if count.Load() != 10 {
		t.Fatalf("handled = %d", count.Load())
	}
}

func TestRedisGroupRetryPending(t *testing.T) {
	bus, mr := redisTestBus(t, RedisBusOptions{StartFromNewest: false, Block: 20 * time.Millisecond, ClaimIdle: time.Millisecond})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var attempts atomic.Int32
	success := make(chan struct{}, 1)
	stop, err := bus.Subscribe(ctx, SubscribeOptions{Topic: "retry", Group: "g"}, func(_ context.Context, msg Message) error {
		if attempts.Add(1) == 1 {
			return errors.New("temporary")
		}
		success <- struct{}{}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	if err := bus.Publish(context.Background(), Message{Topic: "retry", Value: []byte("x")}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-success:
			return
		default:
		}
		mr.FastForward(10 * time.Millisecond)
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("pending message not retried, attempts = %d", attempts.Load())
}

func TestRedisBusLifecycle(t *testing.T) {
	bus, _ := redisTestBus(t, RedisBusOptions{Block: 10 * time.Millisecond})
	if err := bus.HealthCheck(context.Background()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	stop, err := bus.Subscribe(ctx, SubscribeOptions{Topic: "t"}, func(context.Context, Message) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	stop()
	cancel()
	if err := bus.Close(); err != nil {
		t.Fatal(err)
	}
	if err := bus.Publish(context.Background(), Message{Topic: "t"}); err == nil {
		t.Fatal("publish after close should fail")
	}
	if _, err := bus.Subscribe(context.Background(), SubscribeOptions{Topic: "t"}, func(context.Context, Message) error { return nil }); err == nil {
		t.Fatal("subscribe after close should fail")
	}
	if err := bus.HealthCheck(context.Background()); err == nil {
		t.Fatal("health after close should fail")
	}
}

func TestRedisBusValidation(t *testing.T) {
	if _, err := NewRedisBus(nil, RedisBusOptions{}, nil); err == nil {
		t.Fatal("nil client should fail")
	}
	mr := miniredis.RunT(t)
	rdb := redisx.NewClient(redisx.Options{Addr: mr.Addr()})
	defer rdb.Close()
	if _, err := NewRedisBus(rdb, RedisBusOptions{ClaimIdle: -time.Second}, nil); err == nil {
		t.Fatal("negative claim idle should fail")
	}
	bus, _ := NewRedisBus(rdb, RedisBusOptions{Block: 10 * time.Millisecond}, nil)
	if err := bus.Publish(context.Background(), Message{}); err == nil {
		t.Fatal("empty topic should fail")
	}
	if _, err := bus.Subscribe(context.Background(), SubscribeOptions{Topic: "t"}, nil); err == nil {
		t.Fatal("nil handler should fail")
	}
}

func TestRedisGoRedisDriver(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redisx.NewClient(redisx.Options{Addr: mr.Addr(), Driver: redisx.DriverGoRedis})
	t.Cleanup(func() { _ = rdb.Close() })
	bus, err := NewRedisBus(rdb, RedisBusOptions{Block: 20 * time.Millisecond}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bus.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	got := make(chan Message, 1)
	stop, err := bus.Subscribe(ctx, SubscribeOptions{Topic: "go-redis", Group: "g"}, func(_ context.Context, msg Message) error {
		got <- msg
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	if err := bus.Publish(context.Background(), Message{Topic: "go-redis", Value: []byte("hello")}); err != nil {
		t.Fatal(err)
	}
	select {
	case msg := <-got:
		if string(msg.Value) != "hello" {
			t.Fatalf("message = %+v", msg)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for go-redis message")
	}
}

func TestRedisBacklog(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redisx.NewClient(redisx.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	bus, err := NewRedisBus(rdb, RedisBusOptions{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bus.Close() })
	ctx := context.Background()
	if err := bus.Publish(ctx, Message{Topic: "backlog", Value: []byte("x")}); err != nil {
		t.Fatal(err)
	}
	if total, err := bus.Backlog(ctx, "backlog", ""); err != nil || total != 1 {
		t.Fatalf("total = %d %v", total, err)
	}
	if err := rdb.XGroupCreateMkStream(ctx, "backlog", "g", "0").Err(); err != nil {
		t.Fatal(err)
	}
	if _, err := rdb.XReadGroup(ctx, &redisx.XReadGroupArgs{
		Group: "g", Consumer: "c", Streams: []string{"backlog", ">"}, Count: 10,
	}).Result(); err != nil {
		t.Fatal(err)
	}
	if pending, err := bus.Backlog(ctx, "backlog", "g"); err != nil || pending != 1 {
		t.Fatalf("pending = %d %v", pending, err)
	}
}
