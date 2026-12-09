package health_test

import (
	"context"
	"sync"
	"testing"

	"github.com/rapidgo/rapidgo/health"
)

func TestRegistryIgnoresEmptyAndNilCheckers(t *testing.T) {
	registry := health.New()
	registry.Register("", nil)
	registry.Register("nil", nil)
	if results := registry.Check(context.Background()); len(results) != 0 {
		t.Fatalf("nil checker results = %#v", results)
	}
}

func TestRegistryConcurrentRegisterAndCheck(t *testing.T) {
	registry := health.New()
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			registry.Register("db", health.CheckerFunc(func(context.Context) error { return nil }))
		}()
		go func() {
			defer wg.Done()
			_ = registry.Check(context.Background())
		}()
	}
	wg.Wait()
	if results := registry.Check(context.Background()); len(results) != 1 || results["db"] != nil {
		t.Fatalf("results = %#v", results)
	}
}
