package orm

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type rwOrder struct {
	ID   uint
	Name string
}

func (rwOrder) TableName() string { return "rw_orders" }

func openRWDB(t *testing.T, name string) *gorm.DB {
	t.Helper()
	path := filepath.Join(t.TempDir(), name+".db")
	db, err := gorm.Open(sqlite.Open(path), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&rwOrder{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

func seed(t *testing.T, db *gorm.DB, name string) {
	t.Helper()
	if err := db.Create(&rwOrder{Name: name}).Error; err != nil {
		t.Fatal(err)
	}
}

func TestReadWriteRouting(t *testing.T) {
	primary := openRWDB(t, "primary")
	replica1 := openRWDB(t, "replica1")
	replica2 := openRWDB(t, "replica2")
	seed(t, primary, "primary")
	seed(t, replica1, "replica1")
	seed(t, replica2, "replica2")

	plugin, err := NewReadWrite(primary, replica1, replica2)
	if err != nil {
		t.Fatal(err)
	}
	if err := primary.Use(plugin); err != nil {
		t.Fatal(err)
	}
	if plugin.ReplicaCount() != 2 {
		t.Fatalf("replicas = %d", plugin.ReplicaCount())
	}

	find := func(opts ...*gorm.DB) string {
		var rows []rwOrder
		q := primary
		if len(opts) > 0 {
			q = opts[0]
		}
		if err := q.Find(&rows).Error; err != nil {
			t.Fatal(err)
		}
		if len(rows) != 1 {
			t.Fatalf("rows = %+v", rows)
		}
		return rows[0].Name
	}
	if got := find(); got != "replica1" {
		t.Fatalf("first query = %q", got)
	}
	if got := find(); got != "replica2" {
		t.Fatalf("second query = %q", got)
	}
	if got := find(); got != "replica1" {
		t.Fatalf("third query = %q", got)
	}
	if got := find(primary.WithContext(WithPrimary(context.Background()))); got != "primary" {
		t.Fatalf("forced primary = %q", got)
	}
	if !IsPrimary(WithPrimary(context.Background())) || IsPrimary(context.Background()) {
		t.Fatal("IsPrimary mismatch")
	}

	// Count 同样走副本。
	var count int64
	if err := primary.Model(&rwOrder{}).Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("count = %d, %v", count, err)
	}
	var named []rwOrder
	if err := primary.Table("rw_orders").Find(&named).Error; err != nil || len(named) != 1 {
		t.Fatalf("table query = %+v, %v", named, err)
	}

	// 事务内必须走主库。
	if err := primary.Transaction(func(tx *gorm.DB) error {
		var rows []rwOrder
		if err := tx.Find(&rows).Error; err != nil {
			return err
		}
		if len(rows) != 1 || rows[0].Name != "primary" {
			return errors.New("transaction did not read primary")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// 写操作始终主库，副本保持旧值；写后强一致读取需 WithPrimary。
	if err := primary.Create(&rwOrder{Name: "new-primary"}).Error; err != nil {
		t.Fatal(err)
	}
	var primaryRows []rwOrder
	if err := primary.WithContext(WithPrimary(context.Background())).Find(&primaryRows).Error; err != nil || len(primaryRows) != 2 {
		t.Fatalf("primary rows = %+v, %v", primaryRows, err)
	}
	var replicaRows []rwOrder
	if err := primary.Find(&replicaRows).Error; err != nil {
		t.Fatal(err)
	}
	if len(replicaRows) != 1 {
		t.Fatalf("replica should be stale: %+v", replicaRows)
	}
}

func TestReadWriteRows(t *testing.T) {
	primary := openRWDB(t, "primary")
	replica := openRWDB(t, "replica")
	seed(t, replica, "r")
	plugin, _ := NewReadWrite(primary, replica)
	if err := primary.Use(plugin); err != nil {
		t.Fatal(err)
	}
	rows, err := primary.Model(&rwOrder{}).Rows()
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	if !rows.Next() {
		t.Fatal("expected replica row")
	}
	var order rwOrder
	if err := primary.ScanRows(rows, &order); err != nil {
		t.Fatal(err)
	}
	if order.Name != "r" {
		t.Fatalf("row = %+v", order)
	}
}

func TestReadWriteNoReplicas(t *testing.T) {
	primary := openRWDB(t, "primary")
	seed(t, primary, "only")
	plugin, err := NewReadWrite(primary)
	if err != nil {
		t.Fatal(err)
	}
	if err := primary.Use(plugin); err != nil {
		t.Fatal(err)
	}
	var rows []rwOrder
	if err := primary.Find(&rows).Error; err != nil || len(rows) != 1 || rows[0].Name != "only" {
		t.Fatalf("rows = %+v, %v", rows, err)
	}
}

func TestReadWritePingAndValidation(t *testing.T) {
	if _, err := NewReadWrite(nil); err == nil {
		t.Fatal("nil primary should fail")
	}
	primary := openRWDB(t, "primary")
	if _, err := NewReadWrite(primary, nil); err == nil {
		t.Fatal("nil replica should fail")
	}
	replica := openRWDB(t, "replica")
	plugin, err := NewReadWrite(primary, replica)
	if err != nil {
		t.Fatal(err)
	}
	if err := primary.Use(plugin); err != nil {
		t.Fatal(err)
	}
	if err := plugin.Ping(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := plugin.Initialize(nil); err == nil {
		t.Fatal("nil initialize should fail")
	}
}

func TestReadWriteConcurrent(t *testing.T) {
	primary := openRWDB(t, "primary")
	replica := openRWDB(t, "replica")
	seed(t, replica, "r")
	plugin, _ := NewReadWrite(primary, replica)
	if err := primary.Use(plugin); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				var rows []rwOrder
				if err := primary.Find(&rows).Error; err != nil || len(rows) != 1 {
					t.Errorf("rows = %+v, %v", rows, err)
					return
				}
			}
		}()
	}
	wg.Wait()
}
