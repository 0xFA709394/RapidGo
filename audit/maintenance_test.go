package audit

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"

	"github.com/rapidgo/rapidgo/metrics"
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
	registry := metrics.New("test")
	m, err := NewMaintenance(MaintenanceOptions{
		Store: store, Target: target, Retention: 24 * time.Hour,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Metrics: registry,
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
	rec := httptest.NewRecorder()
	registry.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := rec.Body.String()
	if !strings.Contains(body, `test_archive_runs_total{kind="audit",result="ok"} 1`) ||
		!strings.Contains(body, `test_archived_records_total{kind="audit"} 2`) ||
		!strings.Contains(body, `test_archived_objects_total{kind="audit"} 2`) {
		t.Fatalf("archive metrics missing:\n%s", body)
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

func TestMaintenanceConcurrentRun(t *testing.T) {
	store, target, db := maintenanceStore(t)
	now := time.Now().UTC()
	for i := 0; i < 2; i++ {
		if err := db.Create(&Record{CreatedAt: now.Add(-48 * time.Hour), Method: "POST", Path: "/old", Status: 200}).Error; err != nil {
			t.Fatal(err)
		}
	}
	m, err := NewMaintenance(MaintenanceOptions{
		Store: store, Target: target, Retention: 24 * time.Hour,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var total atomic.Int64
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			count, err := m.Run(context.Background())
			if err != nil {
				errs <- err
				return
			}
			total.Add(count)
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if total.Load() != 2 {
		t.Fatalf("archived total = %d", total.Load())
	}
}
