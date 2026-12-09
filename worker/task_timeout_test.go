package worker_test

import (
	"context"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/worker"
)

func TestPoolTaskTimeoutRetries(t *testing.T) {
	opts := testOptions()
	opts.MaxAttempts = 2
	opts.TaskTimeout = 10 * time.Millisecond
	pool, err := worker.New(opts)
	if err != nil {
		t.Fatal(err)
	}
	if err := pool.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	calls := 0
	if err := pool.Submit(context.Background(), "timeout", func(ctx context.Context) error {
		calls++
		if calls == 1 {
			select {
			case <-time.After(50 * time.Millisecond):
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := pool.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("calls = %d, want 2", calls)
	}
}

func TestPoolRejectsNegativeTaskTimeout(t *testing.T) {
	if _, err := worker.New(worker.Options{TaskTimeout: -time.Second}); err == nil {
		t.Fatal("expected negative timeout error")
	}
}
