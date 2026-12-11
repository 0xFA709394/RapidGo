package mq_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/metrics"
	"github.com/rapidgo/rapidgo/mq"
)

func TestConsumerStopWaitsActiveHandler(t *testing.T) {
	bus := mq.NewMemoryBus(nil)
	started := make(chan struct{})
	finished := make(chan struct{})
	consumer := mq.NewConsumer(bus, "graceful", mq.SubscribeOptions{Topic: "orders"}, func(ctx context.Context, msg mq.Message) error {
		close(started)
		<-ctx.Done()
		time.Sleep(20 * time.Millisecond)
		close(finished)
		return nil
	}, nil)
	if err := consumer.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := bus.Publish(context.Background(), mq.Message{Topic: "orders"}); err != nil {
		t.Fatal(err)
	}
	<-started
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := consumer.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-finished:
	default:
		t.Fatal("Stop returned before active handler finished")
	}
}

func TestConsumerStopTimeout(t *testing.T) {
	bus := mq.NewMemoryBus(nil)
	started := make(chan struct{})
	release := make(chan struct{})
	consumer := mq.NewConsumer(bus, "timeout", mq.SubscribeOptions{Topic: "orders"}, func(context.Context, mq.Message) error {
		close(started)
		<-release
		return nil
	}, nil)
	if err := consumer.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	_ = bus.Publish(context.Background(), mq.Message{Topic: "orders"})
	<-started
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := consumer.Stop(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Stop() error = %v", err)
	}
	close(release)
	ctx, cancel = context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := consumer.Stop(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestConsumerConcurrentPublishAndStop(t *testing.T) {
	bus := mq.NewMemoryBus(nil)
	var calls atomic.Int32
	consumer := mq.NewConsumer(bus, "concurrent", mq.SubscribeOptions{Topic: "orders"}, func(context.Context, mq.Message) error {
		calls.Add(1)
		time.Sleep(time.Millisecond)
		return nil
	}, nil)
	if err := consumer.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 50; i++ {
		go func() { _ = bus.Publish(context.Background(), mq.Message{Topic: "orders"}) }()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := consumer.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if calls.Load() > 50 {
		t.Fatalf("handler calls = %d", calls.Load())
	}
}

func TestConsumerHealthCheck(t *testing.T) {
	bus := mq.NewMemoryBus(nil)
	consumer := mq.NewConsumer(bus, "health", mq.SubscribeOptions{Topic: "health"}, func(context.Context, mq.Message) error {
		return nil
	}, nil)
	if err := consumer.HealthCheck(context.Background()); err == nil {
		t.Fatal("consumer should not be healthy before Start")
	}
	if err := consumer.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := consumer.Start(context.Background()); err == nil {
		t.Fatal("double Start should fail")
	}
	if err := consumer.HealthCheck(context.Background()); err != nil {
		t.Fatalf("health after Start = %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := consumer.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if err := consumer.HealthCheck(context.Background()); err == nil {
		t.Fatal("consumer should not be healthy after Stop")
	}
}

func TestConsumerMetrics(t *testing.T) {
	bus := mq.NewMemoryBus(nil)
	done := make(chan struct{})
	registry := metrics.New("test")
	consumer := mq.NewConsumer(bus, "metrics", mq.SubscribeOptions{Topic: "orders"}, func(context.Context, mq.Message) error {
		close(done)
		return nil
	}, nil).WithMetrics(registry)
	if err := consumer.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := bus.Publish(context.Background(), mq.Message{Topic: "orders", Value: []byte("x")}); err != nil {
		t.Fatal(err)
	}
	<-done
	deadline := time.Now().Add(time.Second)
	for {
		rec := httptest.NewRecorder()
		registry.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
		body := rec.Body.String()
		if strings.Contains(body, `test_mq_messages_total{result="ok",topic="orders"} 1`) &&
			strings.Contains(body, "test_mq_handler_duration_seconds_count") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("metrics missing:\n%s", body)
		}
		time.Sleep(time.Millisecond)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_ = consumer.Stop(ctx)
}
