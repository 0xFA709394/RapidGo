package worker_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/worker"
)

func TestPoolStats(t *testing.T) {
	opts := testOptions()
	opts.Workers, opts.QueueSize = 1, 2
	pool, _ := worker.New(opts)
	if stats := pool.Stats(); stats.Stopped {
		t.Fatal("new pool should not be marked stopped")
	}
	if err := pool.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	release := make(chan struct{})
	if err := pool.Submit(context.Background(), "blocking", func(context.Context) error {
		close(started)
		<-release
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	<-started
	if err := pool.Submit(context.Background(), "queued", func(context.Context) error { return nil }); err != nil {
		t.Fatal(err)
	}
	stats := pool.Stats()
	if stats.Workers != 1 || stats.Active != 1 || stats.Queue != 1 || stats.Stopped {
		t.Fatalf("active stats = %#v", stats)
	}
	close(release)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := pool.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	stats = pool.Stats()
	if stats.Active != 0 || stats.Queue != 0 || !stats.Stopped {
		t.Fatalf("stopped stats = %#v", stats)
	}
	if stats.Succeeded != 2 || stats.Failed != 0 || stats.Retries != 0 {
		t.Fatalf("cumulative stats = %#v, want two successes", stats)
	}
}

func TestPoolStatsCountsOutcomesAndActualRetries(t *testing.T) {
	opts := testOptions()
	opts.Workers = 1
	opts.MaxAttempts = 3
	pool, err := worker.New(opts)
	if err != nil {
		t.Fatal(err)
	}
	if err := pool.Start(context.Background()); err != nil {
		t.Fatal(err)
	}

	calls := 0
	if err := pool.Submit(context.Background(), "eventual-success", func(context.Context) error {
		calls++
		if calls < 3 {
			return errors.New("temporary")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := pool.Submit(context.Background(), "final-failure", func(context.Context) error {
		return errors.New("permanent")
	}); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := pool.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	stats := pool.Stats()
	if stats.Succeeded != 1 || stats.Failed != 1 || stats.Retries != 4 {
		t.Fatalf("cumulative stats = %#v, want one success, one failure and four retries", stats)
	}
}
