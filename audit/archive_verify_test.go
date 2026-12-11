package audit

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/rapidgo/rapidgo/storage"
)

func TestVerifyArchive(t *testing.T) {
	target, err := storage.NewLocal(storage.LocalOptions{Root: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	data := []byte("{\"id\":1}\n")
	digest := sha256.Sum256(data)
	checksum := []byte(hex.EncodeToString(digest[:]) + "\n")
	if _, err := target.Put(ctx, "audit/batch.ndjson", bytes.NewReader(data), int64(len(data))); err != nil {
		t.Fatal(err)
	}
	if _, err := target.Put(ctx, "audit/batch.ndjson.sha256", bytes.NewReader(checksum), int64(len(checksum))); err != nil {
		t.Fatal(err)
	}
	if err := VerifyArchive(ctx, target, "audit/batch.ndjson"); err != nil {
		t.Fatal(err)
	}

	if _, err := target.Put(ctx, "audit/batch.ndjson", strings.NewReader("tampered\n"), 9); err != nil {
		t.Fatal(err)
	}
	if err := VerifyArchive(ctx, target, "audit/batch.ndjson"); err == nil {
		t.Fatal("tampered archive should fail")
	}
	if err := VerifyArchive(ctx, target, "audit/missing.ndjson"); err == nil {
		t.Fatal("missing archive should fail")
	}
}

func TestVerifyArchives(t *testing.T) {
	target, err := storage.NewLocal(storage.LocalOptions{Root: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, name := range []string{"a", "b"} {
		data := []byte(name + "\n")
		digest := sha256.Sum256(data)
		checksum := []byte(hex.EncodeToString(digest[:]) + "\n")
		if _, err := target.Put(ctx, "audit/"+name+".ndjson", bytes.NewReader(data), int64(len(data))); err != nil {
			t.Fatal(err)
		}
		if _, err := target.Put(ctx, "audit/"+name+".ndjson.sha256", bytes.NewReader(checksum), int64(len(checksum))); err != nil {
			t.Fatal(err)
		}
	}
	count, err := VerifyArchives(ctx, target, "audit/")
	if err != nil || count != 2 {
		t.Fatalf("verify = %d %v", count, err)
	}
	if err := target.Delete(ctx, "audit/b.ndjson.sha256"); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyArchives(ctx, target, "audit/"); err == nil {
		t.Fatal("missing checksum should fail batch verification")
	}
}
