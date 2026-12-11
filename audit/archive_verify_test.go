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
