package cronx_test

import (
	"context"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/config"
	"github.com/rapidgo/rapidgo/cronx"
)

func TestCronRunsJob(t *testing.T) {
	srv := cronx.NewServer(config.Cron{Enabled: true}, slog.New(slog.NewTextHandler(&discard{}, nil)))

	var mu sync.Mutex
	runs := 0
	// robfig 调度粒度为秒，@every 1s 每秒触发一次
	if err := srv.Add("ticker", "@every 1s", func(ctx context.Context) error {
		mu.Lock()
		runs++
		mu.Unlock()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := srv.Add("failing", "@every 1s", func(ctx context.Context) error {
		return context.DeadlineExceeded
	}); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	if err := srv.Start(ctx); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2300 * time.Millisecond)
	cancel()

	stopCtx, stopCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer stopCancel()
	if err := srv.Stop(stopCtx); err != nil {
		t.Fatalf("stop: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if runs < 2 {
		t.Fatalf("expected >=2 runs, got %d", runs)
	}
}

func TestCronInvalidSpec(t *testing.T) {
	srv := cronx.NewServer(config.Cron{}, nil)
	if err := srv.Add("bad", "not-a-spec", func(ctx context.Context) error { return nil }); err == nil {
		t.Fatal("expected error for invalid spec")
	}
	if err := srv.Add("", "* * * * *", func(ctx context.Context) error { return nil }); err == nil {
		t.Fatal("expected error for empty name")
	}
}

func TestCronBadTimezone(t *testing.T) {
	srv := cronx.NewServer(config.Cron{Timezone: "NoSuch/Zone"}, nil)
	if err := srv.Start(context.Background()); err == nil {
		t.Fatal("expected error for bad timezone")
	}
}

type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }
