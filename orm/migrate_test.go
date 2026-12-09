package orm_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"gorm.io/gorm"

	"github.com/rapidgo/rapidgo/orm"
)

func TestMigratorAppliesInVersionOrderAndReportsStatus(t *testing.T) {
	db := newTestDB(t)
	defer db.Stop(context.Background())
	migrator, err := orm.NewMigrator(db.DB)
	if err != nil {
		t.Fatal(err)
	}
	var order []uint64
	migration := func(version uint64, table string) orm.Migration {
		return orm.Migration{
			Version: version,
			Name:    "create_" + table,
			Up: func(ctx context.Context, tx *gorm.DB) error {
				order = append(order, version)
				return tx.WithContext(ctx).Exec(fmt.Sprintf("CREATE TABLE %s (id INTEGER PRIMARY KEY)", table)).Error
			},
		}
	}
	migrations := []orm.Migration{migration(2, "second"), migration(1, "first")}
	count, err := migrator.Migrate(context.Background(), migrations...)
	if err != nil || count != 2 {
		t.Fatalf("Migrate() = %d, %v", count, err)
	}
	if len(order) != 2 || order[0] != 1 || order[1] != 2 {
		t.Fatalf("migration order = %v", order)
	}
	if !db.Migrator().HasTable("first") || !db.Migrator().HasTable("second") {
		t.Fatal("migration tables were not created")
	}
	count, err = migrator.Migrate(context.Background(), migrations...)
	if err != nil || count != 0 {
		t.Fatalf("second Migrate() = %d, %v", count, err)
	}

	statuses, err := migrator.Status(context.Background(), migrations...)
	if err != nil || len(statuses) != 2 {
		t.Fatalf("Status() = %#v, %v", statuses, err)
	}
	for i, status := range statuses {
		if status.Version != uint64(i+1) || !status.Applied || status.AppliedAt == nil {
			t.Fatalf("status = %#v", status)
		}
	}
}

func TestMigratorFailureRollsBackCurrentMigration(t *testing.T) {
	db := newTestDB(t)
	defer db.Stop(context.Background())
	migrator, _ := orm.NewMigrator(db.DB)
	migrations := []orm.Migration{
		{
			Version: 1,
			Name:    "create_first",
			Up: func(ctx context.Context, tx *gorm.DB) error {
				return tx.WithContext(ctx).Exec("CREATE TABLE first (id INTEGER PRIMARY KEY)").Error
			},
		},
		{
			Version: 2,
			Name:    "broken",
			Up: func(ctx context.Context, tx *gorm.DB) error {
				if err := tx.Exec("CREATE TABLE broken (id INTEGER PRIMARY KEY)").Error; err != nil {
					return err
				}
				return errors.New("invalid migration")
			},
		},
	}
	count, err := migrator.Migrate(context.Background(), migrations...)
	if err == nil || count != 1 {
		t.Fatalf("Migrate() = %d, %v; want one applied and error", count, err)
	}
	if !db.Migrator().HasTable("first") {
		t.Fatal("successful earlier migration was lost")
	}
	if db.Migrator().HasTable("broken") {
		t.Fatal("failed migration table was not rolled back")
	}
	statuses, statusErr := migrator.Status(context.Background(), migrations...)
	if statusErr != nil || statuses[0].Applied != true || statuses[1].Applied != false {
		t.Fatalf("statuses = %#v, %v", statuses, statusErr)
	}
}

func TestMigratorRollback(t *testing.T) {
	db := newTestDB(t)
	defer db.Stop(context.Background())
	migrator, _ := orm.NewMigrator(db.DB)
	migrations := []orm.Migration{
		{
			Version: 1,
			Name:    "create_first",
			Up: func(ctx context.Context, tx *gorm.DB) error {
				return tx.WithContext(ctx).Exec("CREATE TABLE first (id INTEGER PRIMARY KEY)").Error
			},
			Down: func(ctx context.Context, tx *gorm.DB) error {
				return tx.Exec("DROP TABLE first").Error
			},
		},
		{
			Version: 2,
			Name:    "create_second",
			Up: func(ctx context.Context, tx *gorm.DB) error {
				return tx.WithContext(ctx).Exec("CREATE TABLE second (id INTEGER PRIMARY KEY)").Error
			},
			Down: func(ctx context.Context, tx *gorm.DB) error {
				return tx.Exec("DROP TABLE second").Error
			},
		},
	}
	if _, err := migrator.Migrate(context.Background(), migrations...); err != nil {
		t.Fatal(err)
	}
	rolledBack, err := migrator.Rollback(context.Background(), migrations...)
	if err != nil || !rolledBack {
		t.Fatalf("Rollback() = %v, %v", rolledBack, err)
	}
	if db.Migrator().HasTable("second") || !db.Migrator().HasTable("first") {
		t.Fatal("rollback did not drop only latest migration")
	}
	rolledBack, err = migrator.Rollback(context.Background(), migrations...)
	if err != nil || !rolledBack || db.Migrator().HasTable("first") {
		t.Fatalf("second Rollback() = %v, %v", rolledBack, err)
	}
	rolledBack, err = migrator.Rollback(context.Background(), migrations...)
	if err != nil || rolledBack {
		t.Fatalf("empty Rollback() = %v, %v", rolledBack, err)
	}
}

func TestMigratorRejectsInvalidOrChangedMigrations(t *testing.T) {
	db := newTestDB(t)
	defer db.Stop(context.Background())
	migrator, err := orm.NewMigrator(db.DB)
	if err != nil {
		t.Fatal(err)
	}
	up := func(context.Context, *gorm.DB) error { return nil }
	if _, err := migrator.Migrate(context.Background(), orm.Migration{Version: 0, Up: up}); err == nil {
		t.Fatal("expected zero version error")
	}
	if _, err := migrator.Migrate(context.Background(), orm.Migration{Version: 1}); err == nil {
		t.Fatal("expected nil up error")
	}
	if _, err := migrator.Migrate(context.Background(),
		orm.Migration{Version: 1, Name: "one", Up: up},
		orm.Migration{Version: 1, Name: "duplicate", Up: up}); err == nil {
		t.Fatal("expected duplicate version error")
	}
	if _, err := migrator.Migrate(context.Background(), orm.Migration{Version: 1, Name: "original", Up: up}); err != nil {
		t.Fatal(err)
	}
	if _, err := migrator.Migrate(context.Background(), orm.Migration{Version: 1, Name: "changed", Up: up}); err == nil {
		t.Fatal("expected changed migration name error")
	}
}

func TestMigratorRollbackRequiresDown(t *testing.T) {
	db := newTestDB(t)
	defer db.Stop(context.Background())
	migrator, _ := orm.NewMigrator(db.DB)
	migration := orm.Migration{
		Version: 1,
		Name:    "irreversible",
		Up:      func(context.Context, *gorm.DB) error { return nil },
	}
	if _, err := migrator.Migrate(context.Background(), migration); err != nil {
		t.Fatal(err)
	}
	rolledBack, err := migrator.Rollback(context.Background(), migration)
	if err == nil || rolledBack {
		t.Fatalf("Rollback() = %v, %v; want missing down error", rolledBack, err)
	}
	statuses, err := migrator.Status(context.Background(), migration)
	if err != nil || len(statuses) != 1 || !statuses[0].Applied {
		t.Fatalf("statuses = %#v, %v", statuses, err)
	}
}
