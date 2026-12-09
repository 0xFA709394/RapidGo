package inbox_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"

	"github.com/rapidgo/rapidgo/inbox"
	"github.com/rapidgo/rapidgo/mq"
)

func newInbox(t *testing.T) (*inbox.Store, *gorm.DB) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "inbox.db")))
	if err != nil {
		t.Fatal(err)
	}
	store, err := inbox.New(db)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("CREATE TABLE business_events (id INTEGER PRIMARY KEY AUTOINCREMENT, event_id TEXT)").Error; err != nil {
		t.Fatal(err)
	}
	return store, db
}

func TestConsumeMessageCommitsOnce(t *testing.T) {
	store, db := newInbox(t)
	message := mq.Message{Topic: "orders", Value: []byte("payload"), Headers: map[string]string{mq.HeaderEventID: "event-42"}}
	calls := 0
	consume := func(ctx context.Context, tx *gorm.DB) error {
		calls++
		return tx.Exec("INSERT INTO business_events(event_id) VALUES (?)", "event-42").Error
	}
	for i := 0; i < 2; i++ {
		executed, err := store.ConsumeMessage(context.Background(), "billing", message, consume)
		if err != nil {
			t.Fatal(err)
		}
		if executed != (i == 0) {
			t.Fatalf("execution %d = %v", i, executed)
		}
	}
	var businessCount, inboxCount int64
	if err := db.Raw("SELECT COUNT(*) FROM business_events").Scan(&businessCount).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&inbox.Record{}).Count(&inboxCount).Error; err != nil {
		t.Fatal(err)
	}
	if calls != 1 || businessCount != 1 || inboxCount != 1 {
		t.Fatalf("calls = %d, business = %d, inbox = %d", calls, businessCount, inboxCount)
	}
}

func TestConsumeRollsBackBusinessAndRecord(t *testing.T) {
	store, db := newInbox(t)
	calls := 0
	failure := errors.New("temporary")
	executed, err := store.Consume(context.Background(), "billing", "orders", "event-42", []byte("payload"), func(ctx context.Context, tx *gorm.DB) error {
		calls++
		if err := tx.Exec("INSERT INTO business_events(event_id) VALUES (?)", "event-42").Error; err != nil {
			return err
		}
		return failure
	})
	if executed || !errors.Is(err, failure) {
		t.Fatalf("Consume() = %v, %v", executed, err)
	}
	var businessCount, inboxCount int64
	_ = db.Raw("SELECT COUNT(*) FROM business_events").Scan(&businessCount)
	_ = db.Model(&inbox.Record{}).Count(&inboxCount)
	if businessCount != 0 || inboxCount != 0 {
		t.Fatalf("rollback business = %d, inbox = %d", businessCount, inboxCount)
	}
	executed, err = store.Consume(context.Background(), "billing", "orders", "event-42", []byte("payload"), func(context.Context, *gorm.DB) error {
		calls++
		return nil
	})
	if err != nil || !executed || calls != 2 {
		t.Fatalf("retry = %v, %v, calls = %d", executed, err, calls)
	}
}

func TestConsumeSeparatesConsumersAndDetectsConflict(t *testing.T) {
	store, _ := newInbox(t)
	ctx := context.Background()
	noop := func(context.Context, *gorm.DB) error { return nil }
	if executed, err := store.Consume(ctx, "billing", "orders", "event-42", []byte("one"), noop); err != nil || !executed {
		t.Fatalf("first consume = %v, %v", executed, err)
	}
	if executed, err := store.Consume(ctx, "analytics", "orders", "event-42", []byte("one"), noop); err != nil || !executed {
		t.Fatalf("second consumer = %v, %v", executed, err)
	}
	if _, err := store.Consume(ctx, "billing", "orders", "event-42", []byte("different"), noop); !errors.Is(err, inbox.ErrPayloadConflict) {
		t.Fatalf("payload conflict error = %v", err)
	}
}

func TestConsumeRequiresEventID(t *testing.T) {
	store, _ := newInbox(t)
	if _, err := store.ConsumeMessage(context.Background(), "billing", mq.Message{Topic: "orders"}, func(context.Context, *gorm.DB) error { return nil }); !errors.Is(err, mq.ErrEventIDRequired) {
		t.Fatalf("missing event ID error = %v", err)
	}
}

func TestPrune(t *testing.T) {
	store, db := newInbox(t)
	if _, err := store.Consume(context.Background(), "billing", "orders", "event-42", nil, func(context.Context, *gorm.DB) error { return nil }); err != nil {
		t.Fatal(err)
	}
	deleted, err := store.Prune(context.Background(), time.Now().Add(time.Second))
	if err != nil || deleted != 1 {
		t.Fatalf("Prune() = %d, %v", deleted, err)
	}
	var count int64
	_ = db.Model(&inbox.Record{}).Count(&count)
	if count != 0 {
		t.Fatalf("remaining records = %d", count)
	}
}
