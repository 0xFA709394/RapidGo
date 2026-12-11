package outbox

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"

	"github.com/rapidgo/rapidgo/metrics"
	"github.com/rapidgo/rapidgo/mq"
)

type publishFunc func(context.Context, mq.Message) error

func (f publishFunc) Publish(ctx context.Context, msg mq.Message) error { return f(ctx, msg) }

func (f publishFunc) Subscribe(context.Context, mq.SubscribeOptions, mq.Handler) (func(), error) {
	return func() {}, nil
}

func newTestRelay(t *testing.T, bus mq.Bus, opts Options) (*Relay, *gorm.DB) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "outbox.db")))
	if err != nil {
		t.Fatal(err)
	}
	r, err := New(db, bus, opts)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	return r, db
}

func enqueue(t *testing.T, r *Relay, db *gorm.DB, msg mq.Message) {
	t.Helper()
	if err := db.Transaction(func(tx *gorm.DB) error {
		return r.Enqueue(context.Background(), tx, msg)
	}); err != nil {
		t.Fatal(err)
	}
}

func TestEnqueueUsesBusinessTransaction(t *testing.T) {
	r, db := newTestRelay(t, publishFunc(func(context.Context, mq.Message) error { return nil }), Options{})
	ctx := context.Background()

	if err := db.Transaction(func(tx *gorm.DB) error {
		if err := r.Enqueue(ctx, tx, mq.Message{Topic: "rollback", Value: []byte("no")}); err != nil {
			return err
		}
		return errors.New("rollback")
	}); err == nil {
		t.Fatal("expected rollback")
	}
	var count int64
	if err := db.Model(&Event{}).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("rolled back events = %d, want 0", count)
	}

	enqueue(t, r, db, mq.Message{Topic: "commit", Value: []byte("yes")})
	if err := db.Model(&Event{}).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("committed events = %d, want 1", count)
	}
}

func TestFlushPublishesMessageAndRecordsState(t *testing.T) {
	var got mq.Message
	r, db := newTestRelay(t, publishFunc(func(_ context.Context, msg mq.Message) error {
		got = msg
		return nil
	}), Options{})
	enqueue(t, r, db, mq.Message{
		Topic:   "orders",
		Key:     []byte("order-42"),
		Value:   []byte(`{"id":42}`),
		Headers: map[string]string{"tenant": "acme"},
	})

	n, err := r.Flush(context.Background())
	if err != nil || n != 1 {
		t.Fatalf("Flush() = %d, %v; want 1, nil", n, err)
	}
	if got.Topic != "orders" || string(got.Key) != "order-42" || string(got.Value) != `{"id":42}` {
		t.Fatalf("unexpected message: %#v", got)
	}
	if got.Headers["tenant"] != "acme" || got.Headers[EventIDHeader] == "" {
		t.Fatalf("headers = %#v", got.Headers)
	}

	var e Event
	if err := db.First(&e).Error; err != nil {
		t.Fatal(err)
	}
	if e.PublishedAt == nil || e.Attempts != 1 || e.LeaseToken != "" || e.LeaseUntil != nil {
		t.Fatalf("unexpected published event: %#v", e)
	}
	n, err = r.Flush(context.Background())
	if err != nil || n != 0 {
		t.Fatalf("second Flush() = %d, %v; want 0, nil", n, err)
	}
}

func TestFlushRetriesWithBackoff(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	r, db := newTestRelay(t, publishFunc(func(context.Context, mq.Message) error {
		mu.Lock()
		defer mu.Unlock()
		calls++
		if calls == 1 {
			return errors.New("broker unavailable")
		}
		return nil
	}), Options{RetryBackoff: 40 * time.Millisecond, MaxBackoff: 40 * time.Millisecond})
	enqueue(t, r, db, mq.Message{Topic: "retry", Value: []byte("payload")})

	n, err := r.Flush(context.Background())
	if n != 0 || err == nil {
		t.Fatalf("first Flush() = %d, %v; want failure", n, err)
	}
	var e Event
	if err := db.First(&e).Error; err != nil {
		t.Fatal(err)
	}
	if e.Attempts != 1 || e.PublishedAt != nil || e.LastError != "broker unavailable" || e.LeaseToken != "" {
		t.Fatalf("event after failure: %#v", e)
	}

	n, err = r.Flush(context.Background())
	if n != 0 || err != nil {
		t.Fatalf("Flush() before backoff = %d, %v; want 0, nil", n, err)
	}
	time.Sleep(60 * time.Millisecond)
	n, err = r.Flush(context.Background())
	if n != 1 || err != nil {
		t.Fatalf("retry Flush() = %d, %v; want 1, nil", n, err)
	}
	if err := db.First(&e).Error; err != nil {
		t.Fatal(err)
	}
	if e.Attempts != 2 || e.PublishedAt == nil || e.LastError != "" {
		t.Fatalf("event after retry: %#v", e)
	}
}

func TestClaimPreventsConcurrentRelays(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	var mu sync.Mutex
	calls := 0
	bus := publishFunc(func(ctx context.Context, _ mq.Message) error {
		mu.Lock()
		calls++
		mu.Unlock()
		once.Do(func() { close(started) })
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	r1, db := newTestRelay(t, bus, Options{})
	r2, err := New(db, bus, Options{})
	if err != nil {
		t.Fatal(err)
	}
	enqueue(t, r1, db, mq.Message{Topic: "single", Value: []byte("payload")})

	firstDone := make(chan error, 1)
	go func() {
		_, err := r1.Flush(context.Background())
		firstDone <- err
	}()
	<-started
	n, err := r2.Flush(context.Background())
	if n != 0 || err != nil {
		t.Fatalf("concurrent Flush() = %d, %v; want 0, nil", n, err)
	}
	close(release)
	if err := <-firstDone; err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if calls != 1 {
		t.Fatalf("publish calls = %d, want 1", calls)
	}
}

func TestStopCancelsInFlightPublish(t *testing.T) {
	started := make(chan struct{})
	bus := publishFunc(func(ctx context.Context, _ mq.Message) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	})
	r, db := newTestRelay(t, bus, Options{PollInterval: time.Hour})
	enqueue(t, r, db, mq.Message{Topic: "stop", Value: []byte("payload")})
	if err := r.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	<-started
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := r.Stop(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestPruneOnlyPublishedEvents(t *testing.T) {
	r, db := newTestRelay(t, publishFunc(func(context.Context, mq.Message) error {
		return nil
	}), Options{})
	enqueue(t, r, db, mq.Message{Topic: "published", Value: []byte("yes")})
	if n, err := r.Flush(context.Background()); n != 1 || err != nil {
		t.Fatalf("Flush() = %d, %v", n, err)
	}
	enqueue(t, r, db, mq.Message{Topic: "pending", Value: []byte("no")})

	n, err := r.Prune(context.Background(), time.Now().Add(time.Second))
	if err != nil || n != 1 {
		t.Fatalf("Prune() = %d, %v; want 1, nil", n, err)
	}
	var events []Event
	if err := db.Find(&events).Error; err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].Topic != "pending" {
		t.Fatalf("remaining events = %#v", events)
	}
}

func TestRelayEndToEndWithMemoryBus(t *testing.T) {
	bus := mq.NewMemoryBus(nil)
	received := make(chan mq.Message, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stop, err := bus.Subscribe(ctx, mq.SubscribeOptions{Topic: "orders"}, func(_ context.Context, msg mq.Message) error {
		received <- msg
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer stop()

	r, db := newTestRelay(t, bus, Options{PollInterval: 10 * time.Millisecond})
	enqueue(t, r, db, mq.Message{Topic: "orders", Key: []byte("42"), Value: []byte("created")})
	if err := r.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), time.Second)
		defer stopCancel()
		if err := r.Stop(stopCtx); err != nil {
			t.Error(err)
		}
	}()

	select {
	case msg := <-received:
		if msg.Topic != "orders" || string(msg.Key) != "42" || string(msg.Value) != "created" || msg.Headers[EventIDHeader] == "" {
			t.Fatalf("received message = %#v", msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for relayed message")
	}
}

func TestNewValidatesDependencies(t *testing.T) {
	bus := publishFunc(func(context.Context, mq.Message) error { return nil })
	if _, err := New(nil, bus, Options{}); err == nil {
		t.Fatal("expected nil db error")
	}
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "validation.db")))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := New(db, nil, Options{}); err == nil {
		t.Fatal("expected nil bus error")
	}
	if _, err := New(db, bus, Options{PollInterval: -time.Second}); err == nil {
		t.Fatal("expected negative option error")
	}
}

func TestFlushRenewsLeaseWhilePublishing(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	bus := publishFunc(func(context.Context, mq.Message) error {
		close(started)
		<-release
		return nil
	})
	r, db := newTestRelay(t, bus, Options{
		LeaseDuration:      200 * time.Millisecond,
		LeaseRenewInterval: 20 * time.Millisecond,
	})
	registry := metrics.New("test")
	r.WithMetrics(registry)
	enqueue(t, r, db, mq.Message{Topic: "slow", Value: []byte("x")})
	done := make(chan error, 1)
	go func() {
		_, err := r.Flush(context.Background())
		done <- err
	}()
	<-started
	time.Sleep(80 * time.Millisecond)
	var event Event
	if err := db.First(&event).Error; err != nil {
		t.Fatal(err)
	}
	if event.LeaseUntil == nil || time.Until(*event.LeaseUntil) < 150*time.Millisecond {
		t.Fatalf("lease was not renewed: %v", event.LeaseUntil)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	registry.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if !strings.Contains(rec.Body.String(), "test_outbox_lease_renewals_total") {
		t.Fatalf("lease renewal metric missing:\n%s", rec.Body.String())
	}
}
