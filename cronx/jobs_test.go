package cronx_test

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/config"
	"github.com/rapidgo/rapidgo/cronx"
)

func TestJobsReturnsDefinitionsAndNextRun(t *testing.T) {
	srv := cronx.NewServer(config.Cron{}, slog.New(slog.NewTextHandler(&discard{}, nil)))
	locker := lockerFunc(func(context.Context, string, time.Duration) (func(), bool, error) {
		return func() {}, true, nil
	})
	if err := srv.AddJob(cronx.Job{
		Name: "cleanup", Spec: "@every 1h", Timeout: time.Minute,
		Locker: locker, LockRenewInterval: 10 * time.Second,
		Fn: func(context.Context) error { return nil },
	}); err != nil {
		t.Fatal(err)
	}

	before := srv.Jobs()
	if len(before) != 1 {
		t.Fatalf("Jobs() = %#v", before)
	}
	info := before[0]
	if info.Name != "cleanup" || info.Spec != "@every 1h" || info.Timeout != time.Minute ||
		info.LockRenewInterval != 10*time.Second || !info.DistributedLock || !info.NextRun.IsZero() {
		t.Fatalf("job before Start = %#v", info)
	}

	if err := srv.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	running := srv.Jobs()
	if len(running) != 1 || running[0].NextRun.IsZero() {
		t.Fatalf("job after Start = %#v", running)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := srv.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	stopped := srv.Jobs()
	if len(stopped) != 1 || !stopped[0].NextRun.IsZero() {
		t.Fatalf("job after Stop = %#v", stopped)
	}
}
