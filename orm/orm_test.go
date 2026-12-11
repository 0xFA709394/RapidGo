package orm_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/config"
	"github.com/rapidgo/rapidgo/logx"
	"github.com/rapidgo/rapidgo/orm"
)

type testUser struct {
	ID        uint   `gorm:"primaryKey"`
	Name      string `gorm:"size:64;not null"`
	Age       int
	CreatedAt time.Time
	UpdatedAt time.Time
}

func newTestDB(t *testing.T) *orm.DB {
	t.Helper()
	dsn := filepath.Join(t.TempDir(), "test.db")
	db, err := orm.Open(config.DB{
		Enabled:     true,
		Driver:      "sqlite",
		DSN:         dsn,
		AutoMigrate: true,
	}, logx.New(logx.Options{Level: "error"}))
	if err != nil {
		t.Fatal(err)
	}
	return db
}

func TestOpenMigrateAndCRUD(t *testing.T) {
	db := newTestDB(t)
	if db.Name() != "db" {
		t.Fatalf("unexpected name: %s", db.Name())
	}
	ctx := context.Background()
	if err := db.AutoMigrate(&testUser{}).Start(ctx); err != nil {
		t.Fatalf("start (migrate): %v", err)
	}
	t.Cleanup(func() { _ = db.Stop(ctx) })

	u := &testUser{Name: "alice", Age: 20}
	if err := db.Create(u).Error; err != nil {
		t.Fatalf("create: %v", err)
	}
	var got testUser
	if err := db.First(&got, u.ID).Error; err != nil {
		t.Fatalf("first: %v", err)
	}
	if got.Name != "alice" {
		t.Fatalf("unexpected: %+v", got)
	}

	// 分页助手
	for i := 0; i < 5; i++ {
		_ = db.Create(&testUser{Name: "u", Age: i}).Error
	}
	var list []testUser
	var total int64
	q := db.Model(&testUser{})
	if err := q.Count(&total).Error; err != nil {
		t.Fatal(err)
	}
	if err := orm.Page(db.Model(&testUser{}).Order("id"), 2, 2).Find(&list).Error; err != nil {
		t.Fatal(err)
	}
	if total != 6 || len(list) != 2 {
		t.Fatalf("page wrong: total=%d len=%d", total, len(list))
	}
}

func TestPageClamp(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()
	if err := db.AutoMigrate(&testUser{}).Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Stop(ctx) })
	// 极端分页参数不报错即可
	if err := orm.Page(db.Model(&testUser{}), 0, 500).Find(&[]testUser{}).Error; err != nil {
		t.Fatalf("page clamp: %v", err)
	}
}

func TestOpenDisabled(t *testing.T) {
	if _, err := orm.Open(config.DB{Enabled: false}, nil); err == nil {
		t.Fatal("expected error when disabled")
	}
}

func TestOpenUnsupportedDriver(t *testing.T) {
	if _, err := orm.Open(config.DB{Enabled: true, Driver: "oracle", DSN: "x"}, nil); err == nil {
		t.Fatal("expected error for unsupported driver")
	}
}

func TestOpenAppliesPoolSettings(t *testing.T) {
	db, err := orm.Open(config.DB{
		Enabled:         true,
		Driver:          "sqlite",
		DSN:             filepath.Join(t.TempDir(), "pool.db"),
		MaxOpenConns:    7,
		MaxIdleConns:    3,
		ConnMaxLifetime: time.Minute,
		ConnMaxIdleTime: 30 * time.Second,
	}, logx.New(logx.Options{Level: "error"}))
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	if stats := sqlDB.Stats(); stats.MaxOpenConnections != 7 {
		t.Fatalf("max open = %d", stats.MaxOpenConnections)
	}
}
