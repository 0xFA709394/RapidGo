package audit

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"

	"github.com/rapidgo/rapidgo/storage"
)

func maintenanceStore(t *testing.T) (*GormStore, *storage.Local, *gorm.DB) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "audit.db")), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	store, err := NewGormStore(db)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AutoMigrate(); err != nil {
		t.Fatal(err)
	}
	target, err := storage.NewLocal(storage.LocalOptions{Root: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	return store, target, db
}

func TestMaintenanceRun(t *testing.T) {
	store, target, db := maintenanceStore(t)
	now := time.Now().UTC()
	for i := 0; i < 2; i++ {
		if err := db.Create(&Record{CreatedAt: now.Add(-48 * time.Hour), Method: "POST", Path: "/old", Status: 200}).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Create(&Record{CreatedAt: now.Add(-time.Hour), Method: "POST", Path: "/new", Status: 200}).Error; err != nil {
		t.Fatal(err)
	}
	m, err := NewMaintenance(MaintenanceOptions{
		Store: store, Target: target, Retention: 24 * time.Hour,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	archived, err := m.Run(context.Background())
	if err != nil || archived != 2 {
		t.Fatalf("run = %d %v", archived, err)
	}
	var remaining int64
	if err := db.Model(&Record{}).Count(&remaining).Error; err != nil || remaining != 1 {
		t.Fatalf("remaining = %d %v", remaining, err)
	}
}

func TestMaintenanceLifecycle(t *testing.T) {
	store, target, db := maintenanceStore(t)
	now := time.Now().UTC()
	if err := db.Create(&Record{CreatedAt: now.Add(-48 * time.Hour), Method: "POST", Path: "/old", Status: 200}).Error; err != nil {
		t.Fatal(err)
	}
	m, err := NewMaintenance(MaintenanceOptions{
		Store: store, Target: target, Retention: 24 * time.Hour, Interval: 10 * time.Millisecond,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for {
		var remaining int64
		_ = db.Model(&Record{}).Count(&remaining).Error
		if remaining == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("maintenance did not archive old record")
		}
		time.Sleep(5 * time.Millisecond)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := m.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if err := m.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := NewMaintenance(MaintenanceOptions{}); err == nil {
		t.Fatal("empty options should fail")
	}
}
