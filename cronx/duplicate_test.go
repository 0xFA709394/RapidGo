package cronx_test

import (
	"context"
	"testing"

	"github.com/rapidgo/rapidgo/config"
	"github.com/rapidgo/rapidgo/cronx"
)

func TestAddJobRejectsDuplicateName(t *testing.T) {
	srv := cronx.NewServer(config.Cron{}, nil)
	calls := 0
	if err := srv.Add("cleanup", "@daily", func(context.Context) error {
		calls++
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := srv.Add("cleanup", "@hourly", func(context.Context) error {
		calls += 100
		return nil
	}); err == nil {
		t.Fatal("expected duplicate job name error")
	}
	if jobs := srv.Jobs(); len(jobs) != 1 || jobs[0].Spec != "@daily" {
		t.Fatalf("jobs after duplicate rejection = %#v", jobs)
	}
	if err := srv.Run(context.Background(), "cleanup"); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("Run() calls = %d, want original job only", calls)
	}
}
