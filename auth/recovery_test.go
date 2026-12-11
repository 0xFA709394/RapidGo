package auth_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/rapidgo/rapidgo/redisx"

	"github.com/rapidgo/rapidgo/auth"
)

func newRecoveryStore(t *testing.T) (auth.RecoveryCodeStore, *miniredis.Miniredis) {
	t.Helper()
	mr := miniredis.RunT(t)
	store, err := auth.NewRedisRecoveryCodeStore(redisx.NewClient(redisx.Options{Addr: mr.Addr()}), "")
	if err != nil {
		t.Fatal(err)
	}
	return store, mr
}

func TestRecoveryCodesGenerateConsumeAndRevoke(t *testing.T) {
	codes, hashes, err := auth.GenerateRecoveryCodes(8)
	if err != nil {
		t.Fatal(err)
	}
	if len(codes) != 8 || len(hashes) != 8 {
		t.Fatalf("codes = %d, hashes = %d", len(codes), len(hashes))
	}
	seen := map[string]bool{}
	for i, code := range codes {
		if len(code) != 22 || seen[code] || len(hashes[i]) != 64 || hashes[i] != auth.HashToken(code) {
			t.Fatalf("invalid code %q or hash %q", code, hashes[i])
		}
		seen[code] = true
	}
	store, _ := newRecoveryStore(t)
	if err := store.Save(context.Background(), hashes, time.Hour); err != nil {
		t.Fatal(err)
	}
	if err := auth.ConsumeRecoveryCode(context.Background(), store, codes[0]); err != nil {
		t.Fatal(err)
	}
	if err := auth.ConsumeRecoveryCode(context.Background(), store, codes[0]); !errors.Is(err, auth.ErrInvalidRecoveryCode) {
		t.Fatalf("reused recovery code error = %v", err)
	}
	if err := auth.RevokeRecoveryCode(context.Background(), store, codes[1]); err != nil {
		t.Fatal(err)
	}
	if err := auth.ConsumeRecoveryCode(context.Background(), store, codes[1]); !errors.Is(err, auth.ErrInvalidRecoveryCode) {
		t.Fatalf("revoked recovery code error = %v", err)
	}
	if _, _, err := auth.GenerateRecoveryCodes(21); err == nil {
		t.Fatal("expected count error")
	}
}

func TestRecoveryCodeConcurrentConsumeOnlySucceedsOnce(t *testing.T) {
	codes, hashes, err := auth.GenerateRecoveryCodes(1)
	if err != nil {
		t.Fatal(err)
	}
	store, _ := newRecoveryStore(t)
	if err := store.Save(context.Background(), hashes, time.Hour); err != nil {
		t.Fatal(err)
	}
	const count = 10
	var successes atomic.Int32
	var wg sync.WaitGroup
	errs := make(chan error, count)
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := auth.ConsumeRecoveryCode(context.Background(), store, codes[0])
			if err == nil {
				successes.Add(1)
			}
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil && !errors.Is(err, auth.ErrInvalidRecoveryCode) {
			t.Fatalf("unexpected error = %v", err)
		}
	}
	if successes.Load() != 1 {
		t.Fatalf("concurrent successes = %d, want 1", successes.Load())
	}
}

func TestRecoveryCodeExpiry(t *testing.T) {
	codes, hashes, _ := auth.GenerateRecoveryCodes(1)
	store, mr := newRecoveryStore(t)
	if err := store.Save(context.Background(), hashes, time.Hour); err != nil {
		t.Fatal(err)
	}
	mr.FastForward(2 * time.Hour)
	if err := auth.ConsumeRecoveryCode(context.Background(), store, codes[0]); !errors.Is(err, auth.ErrInvalidRecoveryCode) {
		t.Fatalf("expired recovery code error = %v", err)
	}
}
