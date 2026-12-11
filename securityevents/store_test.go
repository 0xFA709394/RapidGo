package securityevents

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"

	"github.com/rapidgo/rapidgo/httpx/middleware"
)

func TestGormStore(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "events.db")), &gorm.Config{})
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
	events := []middleware.SecurityEvent{
		{Time: time.Now().UTC(), Reason: "forbidden", UserID: "u1", Status: 403, Path: "GET /admin"},
		{Time: time.Now().UTC(), Reason: "rate_limited", ClientIP: "1.2.3.4", Status: 429, Path: "POST /login"},
	}
	if err := store.Write(context.Background(), events); err != nil {
		t.Fatal(err)
	}
	var count int64
	if err := db.Model(&Record{}).Count(&count).Error; err != nil || count != 2 {
		t.Fatalf("count = %d %v", count, err)
	}
	var record Record
	if err := db.First(&record, "reason = ?", "forbidden").Error; err != nil || record.UserID != "u1" || record.Status != 403 {
		t.Fatalf("record = %+v %v", record, err)
	}
	if _, err := NewGormStore(nil); err == nil {
		t.Fatal("nil db should fail")
	}
}
