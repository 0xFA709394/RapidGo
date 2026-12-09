package storage_test

import (
	"context"
	"os"
	"testing"

	"github.com/rapidgo/rapidgo/storage"
)

func TestLocalHealthCheck(t *testing.T) {
	root := t.TempDir()
	store, err := storage.NewLocal(storage.LocalOptions{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.HealthCheck(context.Background()); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 0 {
		t.Fatalf("health check left files: %#v, %v", entries, err)
	}
	if err := os.Remove(root); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(root, []byte("not a directory"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := store.HealthCheck(context.Background()); err == nil {
		t.Fatal("expected non-directory root error")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := store.HealthCheck(ctx); err == nil {
		t.Fatal("expected canceled health check error")
	}
}
