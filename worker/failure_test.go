package worker_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/worker"
)

func TestPoolOnFailureReceivesExhaustedTask(t *testing.T) {
	opts := testOptions()
	opts.Workers = 1
	opts.MaxAttempts = 2
	failureErr := errors.New("permanent failure")
	type callback struct {
		name     string
		attempts int
		err      error
	}
	callbacks := make(chan callback, 2)
	opts.OnFailure = func(name string, attempts int, err error) {
		callbacks <- callback{name: name, attempts: attempts, err: err}
	}
	pool, err := worker.New(opts)
	if err != nil {
		t.Fatal(err)
	}
	if err := pool.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := pool.Submit(context.Background(), "failed-task", func(context.Context) error {
		return failureErr
	}); err != nil {
		t.Fatal(err)
	}
	if err := pool.Submit(context.Background(), "successful-task", func(context.Context) error { return nil }); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := pool.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if len(callbacks) != 1 {
		t.Fatalf("callback count = %d, want one", len(callbacks))
	}
	got := <-callbacks
	if got.name != "failed-task" || got.attempts != 2 || !errors.Is(got.err, failureErr) {
		t.Fatalf("callback = %#v", got)
	}
}

func TestPoolFailureHandlerPanicDoesNotStopWorker(t *testing.T) {
	opts := testOptions()
	opts.Workers = 1
	opts.OnFailure = func(string, int, error) { panic("callback boom") }
	pool, err := worker.New(opts)
	if err != nil {
		t.Fatal(err)
	}
	if err := pool.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := pool.Submit(context.Background(), "failed", func(context.Context) error {
		return errors.New("failed")
	}); err != nil {
		t.Fatal(err)
	}
	succeeded := false
	if err := pool.Submit(context.Background(), "success", func(context.Context) error {
		succeeded = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := pool.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if !succeeded {
		t.Fatal("worker should continue after failure callback panic")
	}
	stats := pool.Stats()
	if stats.Failed != 1 || stats.Succeeded != 1 {
		t.Fatalf("stats = %#v", stats)
	}
}
