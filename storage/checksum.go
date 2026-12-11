package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
)

// VerifyChecksum 校验对象与同名 .sha256 sidecar 的 SHA-256。
func VerifyChecksum(ctx context.Context, store Store, key string) error {
	if store == nil {
		return errors.New("storage: checksum store required")
	}
	if key == "" {
		return errors.New("storage: checksum key required")
	}
	source, _, err := store.Get(ctx, key)
	if err != nil {
		return fmt.Errorf("storage: open checksum subject: %w", err)
	}
	hash := sha256.New()
	_, err = io.Copy(hash, source)
	_ = source.Close()
	if err != nil {
		return fmt.Errorf("storage: read checksum subject: %w", err)
	}
	checksum, _, err := store.Get(ctx, key+".sha256")
	if err != nil {
		return fmt.Errorf("storage: open checksum sidecar: %w", err)
	}
	data, readErr := io.ReadAll(io.LimitReader(checksum, 256))
	_ = checksum.Close()
	if readErr != nil {
		return fmt.Errorf("storage: read checksum sidecar: %w", readErr)
	}
	if !strings.EqualFold(strings.TrimSpace(string(data)), hex.EncodeToString(hash.Sum(nil))) {
		return errors.New("storage: checksum mismatch")
	}
	return nil
}

// VerifyChecksums 分页校验 prefix 下全部对象（跳过 .sha256 sidecar）。
func VerifyChecksums(ctx context.Context, store Store, prefix string) (int, error) {
	lister, ok := store.(Lister)
	if !ok {
		return 0, errors.New("storage: checksum store does not support listing")
	}
	if prefix != "" && !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}
	after := ""
	verified := 0
	for {
		objects, err := lister.List(ctx, ListOptions{Prefix: prefix, After: after, Limit: 1000})
		if err != nil {
			return verified, fmt.Errorf("storage: list checksum objects: %w", err)
		}
		if len(objects) == 0 {
			return verified, nil
		}
		for _, object := range objects {
			after = object.Key
			if strings.HasSuffix(object.Key, ".sha256") {
				continue
			}
			if err := VerifyChecksum(ctx, store, object.Key); err != nil {
				return verified, err
			}
			verified++
		}
	}
}
