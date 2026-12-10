package storage_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rapidgo/rapidgo/storage"
)

func TestLocalListPrefixAndCursor(t *testing.T) {
	root := t.TempDir()
	store, err := storage.NewLocal(storage.LocalOptions{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, key := range []string{"avatars/a.txt", "avatars/b.txt", "docs/report.txt"} {
		if _, err := store.Put(ctx, key, strings.NewReader("data"), 4); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{".rapidgo-upload-test", ".rapidgo-health-test"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("temporary"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	first, err := store.List(ctx, storage.ListOptions{Prefix: "avatars/", Limit: 1})
	if err != nil || len(first) != 1 || first[0].Key != "avatars/a.txt" || first[0].Size != 4 || first[0].ModTime.IsZero() {
		t.Fatalf("first page = %#v, %v", first, err)
	}
	second, err := store.List(ctx, storage.ListOptions{Prefix: "avatars/", After: first[0].Key, Limit: 10})
	if err != nil || len(second) != 1 || second[0].Key != "avatars/b.txt" {
		t.Fatalf("second page = %#v, %v", second, err)
	}
	all, err := store.List(ctx, storage.ListOptions{})
	if err != nil || len(all) != 3 || all[0].Key != "avatars/a.txt" || all[2].Key != "docs/report.txt" {
		t.Fatalf("all objects = %#v, %v", all, err)
	}
	file, err := store.List(ctx, storage.ListOptions{Prefix: "docs/report.txt"})
	if err != nil || len(file) != 1 || file[0].Key != "docs/report.txt" {
		t.Fatalf("file prefix = %#v, %v", file, err)
	}
}

func TestLocalListValidationAndCancellation(t *testing.T) {
	store, err := storage.NewLocal(storage.LocalOptions{Root: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.List(context.Background(), storage.ListOptions{Prefix: "../outside"}); !errors.Is(err, storage.ErrInvalidKey) {
		t.Fatalf("unsafe prefix error = %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := store.List(ctx, storage.ListOptions{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled list error = %v", err)
	}
}
