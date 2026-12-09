package worker_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/worker"
)

func testOptions() worker.Options {
	return worker.Options{
		Workers:        2,
		QueueSize:      8,
		InitialBackoff: time.Millisecond,
		MaxBackoff:     2 * time.Millisecond,
		Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
}

func TestPoolSubmitBeforeStart(t *testing.T) {
	pool, err := worker.New(testOptions())
	if err != nil {
		t.Fatal(err)
	}
	err = pool.Submit(context.Background(), "task", func(context.Context) error { return nil })
	if !errors.Is(err, worker.ErrNotRunning) {
		t.Fatalf("Submit() error = %v", err)
	}
}

func TestPoolStopDrainsAcceptedTasks(t *testing.T) {
	opts := testOptions()
	opts.Workers = 1
	pool, _ := worker.New(opts)
	if err := pool.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	for i := 0; i < 5; i++ {
		first := i == 0
		err := pool.Submit(context.Background(), "task", func(context.Context) error {
			calls.Add(1)
			if first {
				close(started)
				<-release
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	<-started
	stopDone := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		stopDone <- pool.Stop(ctx)
	}()
	time.Sleep(20 * time.Millisecond)
	close(release)
	if err := <-stopDone; err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 5 {
		t.Fatalf("executed tasks = %d, want 5", calls.Load())
	}
	if err := pool.Submit(context.Background(), "late", func(context.Context) error { return nil }); !errors.Is(err, worker.ErrStopped) {
		t.Fatalf("Submit() after stop error = %v", err)
	}
}

func TestPoolQueueBackpressure(t *testing.T) {
	opts := testOptions()
	opts.Workers, opts.QueueSize = 1, 1
	pool, _ := worker.New(opts)
	_ = pool.Start(context.Background())
	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	blockingTask := func(context.Context) error {
		calls.Add(1)
		close(started)
		<-release
		return nil
	}
	if err := pool.Submit(context.Background(), "first", blockingTask); err != nil {
		t.Fatal(err)
	}
	<-started
	if err := pool.Submit(context.Background(), "second", func(context.Context) error {
		calls.Add(1)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	err := pool.Submit(ctx, "third", func(context.Context) error { return nil })
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("full queue Submit() error = %v", err)
	}
	close(release)
	stopCtx, stopCancel := context.WithTimeout(context.Background(), time.Second)
	defer stopCancel()
	if err := pool.Stop(stopCtx); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Fatalf("executed tasks = %d, want 2", calls.Load())
	}
}

func TestPoolRetriesAndRecoversPanic(t *testing.T) {
	opts := testOptions()
	opts.MaxAttempts = 3
	pool, _ := worker.New(opts)
	_ = pool.Start(context.Background())
	calls := 0
	if err := pool.Submit(context.Background(), "retry", func(context.Context) error {
		calls++
		if calls == 1 {
			panic("boom")
		}
		if calls == 2 {
			return errors.New("temporary")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	stopCtx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := pool.Stop(stopCtx); err != nil {
		t.Fatal(err)
	}
	if calls != 3 {
		t.Fatalf("task calls = %d, want 3", calls)
	}
}

func TestPoolStopTimeoutCancelsTask(t *testing.T) {
	pool, _ := worker.New(testOptions())
	_ = pool.Start(context.Background())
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
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := pool.Stop(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Stop() error = %v", err)
	}
	close(release)
	stopCtx, stopCancel := context.WithTimeout(context.Background(), time.Second)
	defer stopCancel()
	if err := pool.Stop(stopCtx); err != nil {
		t.Fatal(err)
	}
}

func TestPoolConcurrentSubmitAndStopDoesNotLoseAcceptedTasks(t *testing.T) {
	opts := testOptions()
	opts.Workers, opts.QueueSize = 4, 2
	pool, _ := worker.New(opts)
	_ = pool.Start(context.Background())
	var accepted, executed atomic.Int32
	start := make(chan struct{})
	var submitters sync.WaitGroup
	for i := 0; i < 20; i++ {
		submitters.Add(1)
		go func() {
			defer submitters.Done()
			<-start
			err := pool.Submit(context.Background(), "task", func(context.Context) error {
				executed.Add(1)
				time.Sleep(time.Millisecond)
				return nil
			})
			if err == nil {
				accepted.Add(1)
			} else if !errors.Is(err, worker.ErrStopped) {
				t.Errorf("Submit() error = %v", err)
			}
		}()
	}
	close(start)
	stopDone := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		stopDone <- pool.Stop(ctx)
	}()
	submitters.Wait()
	if err := <-stopDone; err != nil {
		t.Fatal(err)
	}
	if accepted.Load() != executed.Load() {
		t.Fatalf("accepted = %d, executed = %d", accepted.Load(), executed.Load())
	}
}

func TestPoolValidatesOptions(t *testing.T) {
	if _, err := worker.New(worker.Options{Workers: -1}); err == nil {
		t.Fatal("expected negative options error")
	}
	pool, _ := worker.New(testOptions())
	_ = pool.Start(context.Background())
	if err := pool.Start(context.Background()); err == nil {
		t.Fatal("expected second start error")
	}
	if err := pool.Submit(context.Background(), "nil", nil); !errors.Is(err, worker.ErrNilTask) {
		t.Fatalf("nil task error = %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := pool.Stop(ctx); err != nil {
		t.Fatal(err)
	}
}
