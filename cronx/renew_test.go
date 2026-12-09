package cronx_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/config"
	"github.com/rapidgo/rapidgo/cronx"
)

type renewingLocker struct {
	lockerFunc
	renewCalls atomic.Int32
	renewErr   error
	released   atomic.Bool
}

func (l *renewingLocker) Renew(context.Context, string, time.Duration) error {
	l.renewCalls.Add(1)
	return l.renewErr
}

func newRenewingLocker(renewErr error) *renewingLocker {
	locker := &renewingLocker{renewErr: renewErr}
	locker.lockerFunc = func(context.Context, string, time.Duration) (func(), bool, error) {
		return func() { locker.released.Store(true) }, true, nil
	}
	return locker
}

func TestRunRenewsLockDuringLongJob(t *testing.T) {
	locker := newRenewingLocker(nil)
	srv := cronx.NewServer(config.Cron{}, nil)
	if err := srv.AddJob(cronx.Job{
		Name: "long-report", Spec: "@daily", Locker: locker,
		LockRenewInterval: 5 * time.Millisecond,
		Fn: func(context.Context) error {
			time.Sleep(30 * time.Millisecond)
			return nil
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := srv.Run(context.Background(), "long-report"); err != nil {
		t.Fatal(err)
	}
	if locker.renewCalls.Load() < 2 {
		t.Fatalf("renew calls = %d, want at least two", locker.renewCalls.Load())
	}
	if !locker.released.Load() {
		t.Fatal("lock should be released after job")
	}
}

func TestRunCancelsJobWhenRenewalFails(t *testing.T) {
	renewErr := errors.New("lock lost")
	locker := newRenewingLocker(renewErr)
	srv := cronx.NewServer(config.Cron{}, nil)
	if err := srv.AddJob(cronx.Job{
		Name: "long-report", Spec: "@daily", Locker: locker,
		LockRenewInterval: 5 * time.Millisecond,
		Fn: func(ctx context.Context) error {
			<-ctx.Done()
			return ctx.Err()
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := srv.Run(context.Background(), "long-report"); !errors.Is(err, context.Canceled) {
		t.Fatalf("Run() error = %v, want cancellation after renewal failure", err)
	}
	if locker.renewCalls.Load() != 1 || !locker.released.Load() {
		t.Fatalf("renew calls = %d, released = %t", locker.renewCalls.Load(), locker.released.Load())
	}
}

func TestJobRejectsNegativeRenewInterval(t *testing.T) {
	srv := cronx.NewServer(config.Cron{}, nil)
	err := srv.AddJob(cronx.Job{
		Name: "invalid", Spec: "@daily", LockRenewInterval: -time.Second,
		Fn: func(context.Context) error { return nil },
	})
	if err == nil {
		t.Fatal("expected negative renewal interval error")
	}
}
