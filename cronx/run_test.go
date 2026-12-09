package cronx_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/config"
	"github.com/rapidgo/rapidgo/cronx"
)

type lockerFunc func(context.Context, string, time.Duration) (func(), bool, error)

func (f lockerFunc) Acquire(ctx context.Context, name string, ttl time.Duration) (func(), bool, error) {
	return f(ctx, name, ttl)
}

func TestRunExecutesJobWithTimeout(t *testing.T) {
	srv := cronx.NewServer(config.Cron{}, nil)
	if err := srv.AddJob(cronx.Job{
		Name: "cleanup", Spec: "@daily", Timeout: 20 * time.Millisecond,
		Fn: func(ctx context.Context) error {
			if _, ok := ctx.Deadline(); !ok {
				t.Fatal("manual run should inherit job timeout")
			}
			<-ctx.Done()
			return ctx.Err()
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := srv.Run(context.Background(), "cleanup"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Run() error = %v", err)
	}
	if err := srv.Run(context.Background(), "missing"); err == nil {
		t.Fatal("expected unknown job error")
	}
}

func TestRunReleasesLockAndReturnsTaskError(t *testing.T) {
	taskErr := errors.New("task failed")
	released := false
	srv := cronx.NewServer(config.Cron{}, nil)
	if err := srv.AddJob(cronx.Job{
		Name: "report", Spec: "@daily",
		Locker: lockerFunc(func(_ context.Context, name string, ttl time.Duration) (func(), bool, error) {
			if name != "report" || ttl < time.Minute {
				t.Fatalf("Acquire() = %q, %s", name, ttl)
			}
			return func() { released = true }, true, nil
		}),
		Fn: func(context.Context) error { return taskErr },
	}); err != nil {
		t.Fatal(err)
	}
	if err := srv.Run(context.Background(), "report"); !errors.Is(err, taskErr) {
		t.Fatalf("Run() error = %v", err)
	}
	if !released {
		t.Fatal("manual run should release lock")
	}
}

func TestRunLockHeldDoesNotExecute(t *testing.T) {
	srv := cronx.NewServer(config.Cron{}, nil)
	called := false
	if err := srv.AddJob(cronx.Job{
		Name: "report", Spec: "@daily",
		Locker: lockerFunc(func(context.Context, string, time.Duration) (func(), bool, error) {
			return nil, false, nil
		}),
		Fn: func(context.Context) error { called = true; return nil },
	}); err != nil {
		t.Fatal(err)
	}
	if err := srv.Run(context.Background(), "report"); !errors.Is(err, cronx.ErrJobLocked) {
		t.Fatalf("Run() error = %v", err)
	}
	if called {
		t.Fatal("task must not run when lock is held")
	}
}

func TestRunRecoversTaskPanic(t *testing.T) {
	srv := cronx.NewServer(config.Cron{}, nil)
	if err := srv.Add("report", "@daily", func(context.Context) error {
		panic("boom")
	}); err != nil {
		t.Fatal(err)
	}
	if err := srv.Run(context.Background(), "report"); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("Run() panic error = %v", err)
	}
}
