package bulkhead_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/bulkhead"
)

func TestLimiterQueueAndCancellation(t *testing.T) {
	limiter, err := bulkhead.New(1, 1)
	if err != nil {
		t.Fatal(err)
	}
	first, err := limiter.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	waitCtx, cancelWait := context.WithCancel(context.Background())
	waitResult := make(chan error, 1)
	go func() {
		release, err := limiter.Acquire(waitCtx)
		if err == nil {
			release()
		}
		waitResult <- err
	}()
	time.Sleep(20 * time.Millisecond)
	if _, err := limiter.Acquire(context.Background()); !errors.Is(err, bulkhead.ErrFull) {
		t.Fatalf("full queue error = %v", err)
	}
	cancelWait()
	if err := <-waitResult; !errors.Is(err, context.Canceled) {
		t.Fatalf("waiter error = %v", err)
	}
	first()
	first()
	release, err := limiter.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	release()
	release()
}

func TestLimiterDoBoundsConcurrency(t *testing.T) {
	limiter, _ := bulkhead.New(2, 20)
	var current, maximum atomic.Int32
	release := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := limiter.Do(context.Background(), func(context.Context) error {
				value := current.Add(1)
				for {
					observed := maximum.Load()
					if value <= observed || maximum.CompareAndSwap(observed, value) {
						break
					}
				}
				<-release
				current.Add(-1)
				return nil
			})
			if err != nil {
				t.Errorf("Do() error = %v", err)
			}
		}()
	}
	time.Sleep(30 * time.Millisecond)
	close(release)
	wg.Wait()
	if maximum.Load() != 2 || current.Load() != 0 {
		t.Fatalf("maximum = %d, current = %d", maximum.Load(), current.Load())
	}
}

func TestLimiterValidatesInputAndContext(t *testing.T) {
	if _, err := bulkhead.New(0, 0); err == nil {
		t.Fatal("expected concurrency error")
	}
	if _, err := bulkhead.New(1, -1); err == nil {
		t.Fatal("expected queue error")
	}
	limiter, _ := bulkhead.New(1, 0)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := limiter.Acquire(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled Acquire() error = %v", err)
	}
}
