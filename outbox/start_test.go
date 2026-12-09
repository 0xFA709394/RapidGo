package outbox

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"

	"github.com/rapidgo/rapidgo/mq"
)

func TestStartValidatesOutboxTable(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "missing.db")))
	if err != nil {
		t.Fatal(err)
	}
	r, err := New(db, mq.NewMemoryBus(nil), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Start(context.Background()); err == nil {
		t.Fatal("expected missing outbox table error")
	}
}

func TestStartWithMigratedTable(t *testing.T) {
	r, _ := newTestRelay(t, mq.NewMemoryBus(nil), Options{})
	if err := r.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := r.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
}
