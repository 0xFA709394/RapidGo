package auth_test

import (
	"context"
	"errors"
	"testing"

	"github.com/alicebob/miniredis/v2"

	"github.com/rapidgo/rapidgo/auth"
	"github.com/rapidgo/rapidgo/redisx"
)

func TestPasswordHistory(t *testing.T) {
	mr := miniredis.RunT(t)
	client := redisx.NewClient(redisx.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	history, err := auth.NewPasswordHistory(client, auth.PasswordHistoryOptions{Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := history.Add(ctx, "user-1", "hash-old"); err != nil {
		t.Fatal(err)
	}
	if err := history.Check(ctx, "user-1", "hash-old"); !errors.Is(err, auth.ErrPasswordReused) {
		t.Fatalf("reuse check = %v", err)
	}
	if err := history.Check(ctx, "user-1", "hash-new"); err != nil {
		t.Fatal(err)
	}
	if err := history.Add(ctx, "user-1", "hash-new"); err != nil {
		t.Fatal(err)
	}
	if err := history.Add(ctx, "user-1", "hash-newer"); err != nil {
		t.Fatal(err)
	}
	// Limit=2 时 hash-old 被裁剪，不再命中。
	if err := history.Check(ctx, "user-1", "hash-old"); err != nil {
		t.Fatal(err)
	}
	if err := history.Check(ctx, "user-1", "hash-new"); !errors.Is(err, auth.ErrPasswordReused) {
		t.Fatalf("trimmed check = %v", err)
	}
}
