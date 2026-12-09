package storage_test

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rapidgo/rapidgo/storage"
)

func TestLocalPutGetOverwriteAndDelete(t *testing.T) {
	store, err := storage.NewLocal(storage.LocalOptions{Root: t.TempDir(), BaseURL: "https://cdn.example.com/assets"})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	object, err := store.Put(ctx, "avatars/user 1.txt", strings.NewReader("first"), 5)
	if err != nil || object.Key != "avatars/user 1.txt" || object.Size != 5 {
		t.Fatalf("Put() = %#v, %v", object, err)
	}
	body, metadata, err := store.Get(ctx, object.Key)
	if err != nil {
		t.Fatal(err)
	}
	content, _ := io.ReadAll(body)
	_ = body.Close()
	if string(content) != "first" || metadata.Size != 5 {
		t.Fatalf("Get() = %q, %#v", content, metadata)
	}
	publicURL, err := store.PublicURL(object.Key)
	if err != nil || publicURL != "https://cdn.example.com/assets/avatars/user%201.txt" {
		t.Fatalf("PublicURL() = %q, %v", publicURL, err)
	}

	if _, err := store.Put(ctx, object.Key, strings.NewReader("replacement"), -1); err != nil {
		t.Fatal(err)
	}
	body, _, err = store.Get(ctx, object.Key)
	if err != nil {
		t.Fatal(err)
	}
	content, _ = io.ReadAll(body)
	_ = body.Close()
	if string(content) != "replacement" {
		t.Fatalf("overwritten content = %q", content)
	}
	if err := store.Delete(ctx, object.Key); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.Get(ctx, object.Key); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("Get() after delete error = %v", err)
	}
	if err := store.Delete(ctx, object.Key); err != nil {
		t.Fatalf("second Delete() error = %v", err)
	}
}

func TestLocalRejectsUnsafeKeys(t *testing.T) {
	root := t.TempDir()
	store, err := storage.NewLocal(storage.LocalOptions{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	keys := []string{"", ".", "..", "../secret", "a/../../secret", "/absolute", `a\windows`, "a//b", "a/"}
	for _, key := range keys {
		t.Run(key, func(t *testing.T) {
			if _, err := store.Put(context.Background(), key, strings.NewReader("data"), 4); !errors.Is(err, storage.ErrInvalidKey) {
				t.Fatalf("Put(%q) error = %v", key, err)
			}
			if _, _, err := store.Get(context.Background(), key); !errors.Is(err, storage.ErrInvalidKey) {
				t.Fatalf("Get(%q) error = %v", key, err)
			}
		})
	}
}

func TestLocalEnforcesSizeAndDeclaredLength(t *testing.T) {
	store, err := storage.NewLocal(storage.LocalOptions{Root: t.TempDir(), MaxBytes: 5})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := store.Put(ctx, "declared", strings.NewReader("123456"), 6); !errors.Is(err, storage.ErrTooLarge) {
		t.Fatalf("declared size error = %v", err)
	}
	if _, err := store.Put(ctx, "actual", strings.NewReader("123456"), -1); !errors.Is(err, storage.ErrTooLarge) {
		t.Fatalf("actual size error = %v", err)
	}
	if _, err := store.Put(ctx, "short", strings.NewReader("123"), 4); !errors.Is(err, storage.ErrSizeMismatch) {
		t.Fatalf("short content error = %v", err)
	}
	if _, err := store.Put(ctx, "long", strings.NewReader("12345"), 4); !errors.Is(err, storage.ErrSizeMismatch) {
		t.Fatalf("long content error = %v", err)
	}
}

type failingReader struct {
	read bool
}

func (r *failingReader) Read(buffer []byte) (int, error) {
	if !r.read {
		r.read = true
		return copy(buffer, "partial"), errors.New("read failed")
	}
	return 0, errors.New("read failed")
}

func TestLocalFailedWritePreservesPreviousObject(t *testing.T) {
	root := t.TempDir()
	store, err := storage.NewLocal(storage.LocalOptions{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := store.Put(ctx, "report.txt", strings.NewReader("original"), 8); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Put(ctx, "report.txt", &failingReader{}, -1); err == nil {
		t.Fatal("expected failing reader error")
	}
	body, _, err := store.Get(ctx, "report.txt")
	if err != nil {
		t.Fatal(err)
	}
	content, _ := io.ReadAll(body)
	_ = body.Close()
	if string(content) != "original" {
		t.Fatalf("object after failed overwrite = %q", content)
	}
	matches, err := filepath.Glob(filepath.Join(root, ".rapidgo-upload-*"))
	if err != nil || len(matches) != 0 {
		t.Fatalf("temporary files = %#v, %v", matches, err)
	}
}

func TestLocalHonorsCanceledContext(t *testing.T) {
	store, err := storage.NewLocal(storage.LocalOptions{Root: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := store.Put(ctx, "canceled", strings.NewReader("data"), 4); !errors.Is(err, context.Canceled) {
		t.Fatalf("Put() error = %v", err)
	}
	if _, _, err := store.Get(ctx, "canceled"); !errors.Is(err, context.Canceled) {
		t.Fatalf("Get() error = %v", err)
	}
}

func TestLocalPublicURLRequiresBaseURL(t *testing.T) {
	store, err := storage.NewLocal(storage.LocalOptions{Root: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.PublicURL("file.txt"); !errors.Is(err, storage.ErrPublicURLUnsupported) {
		t.Fatalf("PublicURL() error = %v", err)
	}
}

func TestNewLocalCreatesRoot(t *testing.T) {
	root := filepath.Join(t.TempDir(), "nested", "storage")
	if _, err := storage.NewLocal(storage.LocalOptions{Root: root}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		t.Fatalf("root stat = %#v, %v", info, err)
	}
}
