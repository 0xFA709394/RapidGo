package outbox

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/mq"
)

func TestStatsGetAndRetryNow(t *testing.T) {
	calls := 0
	r, db := newTestRelay(t, publishFunc(func(context.Context, mq.Message) error {
		calls++
		if calls == 1 {
			return errors.New("temporary")
		}
		return nil
	}), Options{RetryBackoff: time.Hour})
	enqueue(t, r, db, mq.Message{Topic: "orders", Value: []byte("payload")})
	if _, err := r.Flush(context.Background()); err == nil {
		t.Fatal("expected first publish failure")
	}
	stats, err := r.Stats(context.Background())
	if err != nil || stats.Pending != 1 || stats.Failed != 1 || stats.Published != 0 {
		t.Fatalf("Stats() = %#v, %v", stats, err)
	}
	var event Event
	if err := db.First(&event).Error; err != nil {
		t.Fatal(err)
	}
	got, err := r.Get(context.Background(), event.ID)
	if err != nil || got.Topic != "orders" {
		t.Fatalf("Get() = %#v, %v", got, err)
	}
	if err := r.RetryNow(context.Background(), event.ID); err != nil {
		t.Fatal(err)
	}
	if n, err := r.Flush(context.Background()); n != 1 || err != nil {
		t.Fatalf("retry Flush() = %d, %v", n, err)
	}
	stats, _ = r.Stats(context.Background())
	if stats.Pending != 0 || stats.Failed != 0 || stats.Published != 1 {
		t.Fatalf("stats after retry = %#v", stats)
	}
	if err := r.RetryNow(context.Background(), event.ID); !errors.Is(err, ErrEventNotFound) {
		t.Fatalf("published RetryNow() error = %v", err)
	}
	if err := r.RetryNow(context.Background(), 99999); !errors.Is(err, ErrEventNotFound) {
		t.Fatalf("missing RetryNow() error = %v", err)
	}

	enqueue(t, r, db, mq.Message{Topic: "pending", Value: []byte("next")})
	if err := db.Model(&Event{}).Where("topic = ?", "pending").Updates(map[string]any{
		"lease_token": "other-node", "lease_until": time.Now().Add(time.Minute),
	}).Error; err != nil {
		t.Fatal(err)
	}
	stats, _ = r.Stats(context.Background())
	if stats.Pending != 1 || stats.Leased != 1 || stats.Failed != 0 {
		t.Fatalf("leased stats = %#v", stats)
	}
}
