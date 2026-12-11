package storage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
)

func TestVerifyChecksum(t *testing.T) {
	store, err := NewLocal(LocalOptions{Root: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	data := []byte("payload")
	digest := sha256.Sum256(data)
	checksum := []byte(hex.EncodeToString(digest[:]) + "\n")
	if _, err := store.Put(ctx, "a.bin", bytes.NewReader(data), int64(len(data))); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Put(ctx, "a.bin.sha256", bytes.NewReader(checksum), int64(len(checksum))); err != nil {
		t.Fatal(err)
	}
	if err := VerifyChecksum(ctx, store, "a.bin"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Put(ctx, "a.bin", strings.NewReader("tampered"), 8); err != nil {
		t.Fatal(err)
	}
	if err := VerifyChecksum(ctx, store, "a.bin"); err == nil {
		t.Fatal("tampered payload should fail")
	}
	if _, err := VerifyChecksums(ctx, store, ""); err == nil {
		t.Fatal("batch verify should fail")
	}
}
