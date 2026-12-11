package orm_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/rapidgo/rapidgo/orm"
)

func TestSQLMigrationsFromFS(t *testing.T) {
	fsys := fstest.MapFS{
		"migrations/0001_create_users.up.sql":    {Data: []byte(`CREATE TABLE users (id INTEGER PRIMARY KEY, name TEXT); CREATE INDEX idx_users_name ON users(name);`)},
		"migrations/0001_create_users.down.sql":  {Data: []byte(`DROP TABLE users;`)},
		"migrations/0002_create_orders.up.sql":   {Data: []byte(`CREATE TABLE orders (id INTEGER PRIMARY KEY, user_id INTEGER); INSERT INTO users (id, name) VALUES (1, 'alice');`)},
		"migrations/0002_create_orders.down.sql": {Data: []byte(`DROP TABLE orders;`)},
		"migrations/README.md":                   {Data: []byte("ignored")},
	}
	migrations, err := orm.LoadMigrationsFS(fsys, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	if len(migrations) != 2 || migrations[0].Version != 1 || migrations[0].Name != "create_users" ||
		migrations[1].Version != 2 || migrations[0].Down == nil || migrations[1].Down == nil {
		t.Fatalf("migrations = %+v", migrations)
	}

	db := newTestDB(t)
	defer db.Stop(context.Background())
	migrator, err := orm.NewMigrator(db.DB)
	if err != nil {
		t.Fatal(err)
	}
	count, err := migrator.Migrate(context.Background(), migrations...)
	if err != nil || count != 2 {
		t.Fatalf("migrate = %d, %v", count, err)
	}
	if !db.Migrator().HasTable("users") || !db.Migrator().HasTable("orders") {
		t.Fatal("tables not created")
	}
	var name string
	if err := db.DB.Raw("SELECT name FROM users WHERE id = 1").Scan(&name).Error; err != nil || name != "alice" {
		t.Fatalf("insert = %q, %v", name, err)
	}
	ok, err := migrator.Rollback(context.Background(), migrations...)
	if err != nil || !ok || db.Migrator().HasTable("orders") {
		t.Fatalf("rollback 2 = %v %v", ok, err)
	}
	ok, err = migrator.Rollback(context.Background(), migrations...)
	if err != nil || !ok || db.Migrator().HasTable("users") {
		t.Fatalf("rollback 1 = %v %v", ok, err)
	}
	ok, err = migrator.Rollback(context.Background(), migrations...)
	if err != nil || ok {
		t.Fatalf("rollback empty = %v %v", ok, err)
	}
}

func TestSQLMigrationWithoutDown(t *testing.T) {
	migration := orm.SQLMigration(1, "up_only", "CREATE TABLE x (id INTEGER);", "")
	if migration.Down != nil {
		t.Fatal("down should be nil")
	}
	fsys := fstest.MapFS{
		"m/0001_a.up.sql": {Data: []byte("CREATE TABLE a (id INTEGER);")},
	}
	migrations, err := orm.LoadMigrationsFS(fsys, "m")
	if err != nil || len(migrations) != 1 || migrations[0].Down != nil {
		t.Fatalf("migrations = %+v, %v", migrations, err)
	}
}

func TestLoadMigrationsDir(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "0001_init.up.sql"), []byte("CREATE TABLE t (id INTEGER);"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "0001_init.down.sql"), []byte("DROP TABLE t;"), 0o644); err != nil {
		t.Fatal(err)
	}
	migrations, err := orm.LoadMigrationsDir(dir)
	if err != nil || len(migrations) != 1 || migrations[0].Down == nil {
		t.Fatalf("migrations = %+v, %v", migrations, err)
	}
	if _, err := orm.LoadMigrationsDir(""); err == nil {
		t.Fatal("empty dir should fail")
	}
}

func TestLoadMigrationsErrors(t *testing.T) {
	cases := []fstest.MapFS{
		{"m/0001_a.down.sql": {Data: []byte("DROP TABLE a;")}},
		{"m/0001_a.up.sql": {Data: []byte("SELECT 1;")}, "m/0001_b.up.sql": {Data: []byte("SELECT 2;")}},
		{"m/0000_a.up.sql": {Data: []byte("SELECT 1;")}},
	}
	for _, fsys := range cases {
		if _, err := orm.LoadMigrationsFS(fsys, "m"); err == nil {
			t.Fatalf("case %v should fail", fsys)
		}
	}
	if _, err := orm.LoadMigrationsFS(nil, "m"); err == nil {
		t.Fatal("nil fs should fail")
	}
	if _, err := orm.LoadMigrationsFS(fstest.MapFS{}, "missing"); err == nil {
		t.Fatal("missing dir should fail")
	}
}
