package scaffold

import (
	"go/format"
	"strings"
	"testing"
)

func TestRenderMigration(t *testing.T) {
	path, migration, registry, err := RenderMigration(MigrationData{
		Version: 42, Name: "Add Users Table", Framework: "github.com/rapidgo/rapidgo",
	})
	if err != nil {
		t.Fatal(err)
	}
	if path != "internal/database/42_add_users_table.go" {
		t.Fatalf("migration path = %s", path)
	}
	for _, want := range []string{"Version: 42", `Name:    "add_users_table"`, "Up: func", "Down: func"} {
		if !strings.Contains(string(migration), want) {
			t.Fatalf("migration missing %q:\n%s", want, migration)
		}
	}
	for _, want := range []string{"var migrations []orm.Migration", "func Migrate", "func Rollback"} {
		if !strings.Contains(string(registry), want) {
			t.Fatalf("registry missing %q:\n%s", want, registry)
		}
	}
	if _, err := format.Source(migration); err != nil {
		t.Fatalf("migration format: %v", err)
	}
	if _, err := format.Source(registry); err != nil {
		t.Fatalf("registry format: %v", err)
	}
}

func TestRenderMigrateCommand(t *testing.T) {
	source, err := RenderMigrateCommand("example.com/app", "github.com/rapidgo/rapidgo")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"example.com/app/internal/database", `"up"`, `"status"`, `"down"`, "database.Status"} {
		if !strings.Contains(string(source), want) {
			t.Fatalf("command missing %q:\n%s", want, source)
		}
	}
	if _, err := format.Source(source); err != nil {
		t.Fatalf("command format: %v", err)
	}
}

func TestNormalizeMigrationName(t *testing.T) {
	if got := NormalizeMigrationName(" Add-user_status!! "); got != "add_user_status" {
		t.Fatalf("normalized name = %q", got)
	}
	if _, _, _, err := RenderMigration(MigrationData{Version: 1, Name: "!!!", Framework: "x"}); err == nil {
		t.Fatal("expected empty normalized name error")
	}
}
