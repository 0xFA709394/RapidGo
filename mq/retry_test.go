package mq_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/mq"
)

type recordingPublisher struct {
	mu       sync.Mutex
	messages []mq.Message
	err      error
}

func (p *recordingPublisher) Publish(_ context.Context, msg mq.Message) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.messages = append(p.messages, msg)
	return p.err
}

func (p *recordingPublisher) Subscribe(context.Context, mq.SubscribeOptions, mq.Handler) (func(), error) {
	return func() {}, nil
}

func retryTestOptions() mq.RetryOptions {
	return mq.RetryOptions{
		MaxAttempts:    4,
		InitialBackoff: time.Millisecond,
		MaxBackoff:     2 * time.Millisecond,
		Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
}

func TestRetryHandlerRetriesUntilSuccess(t *testing.T) {
	opts := retryTestOptions()
	calls := 0
	var attempts []int
	originalHeaders := map[string]string{"tenant": "acme"}
	handler, err := mq.NewRetryHandler(func(_ context.Context, msg mq.Message) error {
		calls++
		attempt, _ := strconv.Atoi(msg.Headers[mq.HeaderRetryAttempt])
		attempts = append(attempts, attempt)
		if calls < 3 {
			return errors.New("temporary")
		}
		return nil
	}, opts)
	if err != nil {
		t.Fatal(err)
	}
	msg := mq.Message{Topic: "orders", Value: []byte("payload"), Headers: originalHeaders}
	if err := handler(context.Background(), msg); err != nil {
		t.Fatal(err)
	}
	if calls != 3 || len(attempts) != 3 || attempts[0] != 1 || attempts[1] != 2 || attempts[2] != 3 {
		t.Fatalf("calls = %d, attempts = %v", calls, attempts)
	}
	if _, ok := originalHeaders[mq.HeaderRetryAttempt]; ok {
		t.Fatal("handler mutated original message headers")
	}
}

func TestRetryHandlerPublishesDeadLetter(t *testing.T) {
	publisher := &recordingPublisher{}
	opts := retryTestOptions()
	opts.MaxAttempts = 3
	opts.DeadLetterTopic = "orders.dead"
	opts.Publisher = publisher
	handler, err := mq.NewRetryHandler(func(context.Context, mq.Message) error {
		return errors.New("cannot process")
	}, opts)
	if err != nil {
		t.Fatal(err)
	}
	original := mq.Message{
		Topic:   "orders",
		Key:     []byte("42"),
		Value:   []byte("payload"),
		Headers: map[string]string{"tenant": "acme"},
	}
	if err := handler(context.Background(), original); err != nil {
		t.Fatalf("dead-lettered handler error = %v", err)
	}
	if len(publisher.messages) != 1 {
		t.Fatalf("dead letters = %d, want 1", len(publisher.messages))
	}
	dead := publisher.messages[0]
	if dead.Topic != "orders.dead" || string(dead.Key) != "42" || string(dead.Value) != "payload" {
		t.Fatalf("dead letter = %#v", dead)
	}
	if dead.Headers["tenant"] != "acme" || dead.Headers[mq.HeaderOriginalTopic] != "orders" ||
		dead.Headers[mq.HeaderRetryAttempt] != "3" || dead.Headers[mq.HeaderLastError] != "cannot process" ||
		dead.Headers[mq.HeaderDeadLetteredAt] == "" {
		t.Fatalf("dead-letter headers = %#v", dead.Headers)
	}
}

func TestRetryHandlerSkipsPermanentError(t *testing.T) {
	publisher := &recordingPublisher{}
	opts := retryTestOptions()
	opts.DeadLetterTopic = "dead"
	opts.Publisher = publisher
	calls := 0
	handler, err := mq.NewRetryHandler(func(context.Context, mq.Message) error {
		calls++
		return mq.MarkPermanent(errors.New("invalid payload"))
	}, opts)
	if err != nil {
		t.Fatal(err)
	}
	if err := handler(context.Background(), mq.Message{Topic: "input"}); err != nil {
		t.Fatal(err)
	}
	if calls != 1 || len(publisher.messages) != 1 || publisher.messages[0].Headers[mq.HeaderRetryAttempt] != "1" {
		t.Fatalf("calls = %d, dead letters = %#v", calls, publisher.messages)
	}
}

func TestRetryHandlerReturnsDeadLetterPublishFailure(t *testing.T) {
	publishErr := errors.New("broker unavailable")
	publisher := &recordingPublisher{err: publishErr}
	opts := retryTestOptions()
	opts.MaxAttempts = 1
	opts.DeadLetterTopic = "dead"
	opts.Publisher = publisher
	handler, err := mq.NewRetryHandler(func(context.Context, mq.Message) error {
		return errors.New("handler failed")
	}, opts)
	if err != nil {
		t.Fatal(err)
	}
	if err := handler(context.Background(), mq.Message{Topic: "input"}); !errors.Is(err, publishErr) {
		t.Fatalf("handler error = %v, want publisher error", err)
	}
}

func TestRetryHandlerHonorsContextDuringBackoff(t *testing.T) {
	opts := retryTestOptions()
	opts.InitialBackoff = time.Hour
	opts.MaxBackoff = time.Hour
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	handler, err := mq.NewRetryHandler(func(context.Context, mq.Message) error {
		calls++
		cancel()
		return errors.New("temporary")
	}, opts)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if err := handler(ctx, mq.Message{Topic: "input"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("handler error = %v", err)
	}
	if calls != 1 || time.Since(start) > time.Second {
		t.Fatalf("calls = %d, elapsed = %s", calls, time.Since(start))
	}
}

func TestRetryHandlerWithMemoryBus(t *testing.T) {
	bus := mq.NewMemoryBus(nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	calls := 0
	succeeded := make(chan struct{})
	handler, err := mq.NewRetryHandler(func(_ context.Context, msg mq.Message) error {
		calls++
		if calls == 1 {
			return errors.New("temporary")
		}
		close(succeeded)
		return nil
	}, retryTestOptions())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bus.Subscribe(ctx, mq.SubscribeOptions{Topic: "orders"}, handler); err != nil {
		t.Fatal(err)
	}
	if err := bus.Publish(ctx, mq.Message{Topic: "orders", Value: []byte("payload")}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-succeeded:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for retried memory message")
	}
}

func TestNewRetryHandlerValidatesOptions(t *testing.T) {
	next := func(context.Context, mq.Message) error { return nil }
	if _, err := mq.NewRetryHandler(nil, mq.RetryOptions{}); err == nil {
		t.Fatal("expected nil handler error")
	}
	if _, err := mq.NewRetryHandler(next, mq.RetryOptions{MaxAttempts: -1}); err == nil {
		t.Fatal("expected negative options error")
	}
	if _, err := mq.NewRetryHandler(next, mq.RetryOptions{DeadLetterTopic: "dead"}); err == nil {
		t.Fatal("expected missing publisher error")
	}
}
