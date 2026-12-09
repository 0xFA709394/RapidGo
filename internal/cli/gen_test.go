package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGenMigrationCommand(t *testing.T) {
	workingDirectory, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(workingDirectory) })
	if err := os.WriteFile("go.mod", []byte("module example.com/app\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cmd := newGenMigrationCmd()
	cmd.SetArgs([]string{"add_users", "--version", "42"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	migrationPath := filepath.Join("internal", "database", "42_add_users.go")
	migration, err := os.ReadFile(migrationPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(migration), "Version: 42") {
		t.Fatalf("migration = %s", migration)
	}
	registry, err := os.ReadFile(filepath.Join("internal", "database", "migrations.go"))
	if err != nil || !strings.Contains(string(registry), "func Migrate") || !strings.Contains(string(registry), "func Status") {
		t.Fatalf("registry = %s, %v", registry, err)
	}
	if _, err := os.Stat(filepath.Join("cmd", "migrate", "main.go")); err != nil {
		t.Fatalf("migrate command missing: %v", err)
	}

	second := newGenMigrationCmd()
	second.SetArgs([]string{"add_other", "--version", "42"})
	if err := second.Execute(); err == nil {
		t.Fatal("expected duplicate version error")
	}
	third := newGenMigrationCmd()
	third.SetArgs([]string{"add_other", "--version", "43"})
	if err := third.Execute(); err != nil {
		t.Fatal(err)
	}
	updatedRegistry, _ := os.ReadFile(filepath.Join("internal", "database", "migrations.go"))
	if string(updatedRegistry) != string(registry) {
		t.Fatal("registry was overwritten on subsequent generation")
	}
}
