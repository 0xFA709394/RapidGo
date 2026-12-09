package outbox

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"

	"github.com/rapidgo/rapidgo/mq"
)

func TestHealthCheckPendingLimit(t *testing.T) {
	r, db := newTestRelay(t, mq.NewMemoryBus(nil), Options{MaxPending: 1})
	if err := r.HealthCheck(context.Background()); err != nil {
		t.Fatal(err)
	}
	enqueue(t, r, db, mq.Message{Topic: "one", Value: []byte("x")})
	enqueue(t, r, db, mq.Message{Topic: "two", Value: []byte("x")})
	if err := r.HealthCheck(context.Background()); err == nil {
		t.Fatal("expected pending limit error")
	}
}

func TestHealthCheckMissingTable(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "missing.db")))
	if err != nil {
		t.Fatal(err)
	}
	r, err := New(db, mq.NewMemoryBus(nil), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.HealthCheck(context.Background()); err == nil {
		t.Fatal("expected missing table error")
	}
}
