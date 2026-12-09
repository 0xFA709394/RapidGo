package health_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/health"
)

func TestCheckRunsDependenciesConcurrently(t *testing.T) {
	registry := health.New()
	for _, name := range []string{"db", "cache"} {
		registry.Register(name, health.CheckerFunc(func(context.Context) error {
			time.Sleep(100 * time.Millisecond)
			return nil
		}))
	}
	started := time.Now()
	results := registry.Check(context.Background())
	elapsed := time.Since(started)
	if len(results) != 2 || results["db"] != nil || results["cache"] != nil {
		t.Fatalf("results = %#v", results)
	}
	if elapsed > 180*time.Millisecond {
		t.Fatalf("checks were serialized: %s", elapsed)
	}
}

func TestCheckTimeoutMarksUnfinishedDependencies(t *testing.T) {
	registry := health.New()
	registry.Register("slow", health.CheckerFunc(func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	}))
	registry.Register("failed", health.CheckerFunc(func(context.Context) error {
		return errors.New("connection refused")
	}))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	started := time.Now()
	results := registry.Check(ctx)
	if len(results) != 2 || results["slow"] == nil || results["failed"] == nil || time.Since(started) > time.Second {
		t.Fatalf("timeout results = %#v, elapsed = %s", results, time.Since(started))
	}
}

func TestCheckEmptyRegistry(t *testing.T) {
	if results := health.New().Check(context.Background()); len(results) != 0 {
		t.Fatalf("empty results = %#v", results)
	}
}
