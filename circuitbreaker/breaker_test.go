package circuitbreaker

import (
	"errors"
	"testing"
	"time"
)

func TestBreakerOpensAndRecovers(t *testing.T) {
	breaker, err := New(Options{FailureThreshold: 2, SuccessThreshold: 2, OpenTimeout: time.Minute, HalfOpenMax: 1})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	breaker.now = func() time.Time { return now }
	for i := 0; i < 2; i++ {
		permit, err := breaker.Acquire()
		if err != nil {
			t.Fatal(err)
		}
		permit.Record(false)
	}
	if breaker.State() != Open {
		t.Fatalf("state = %s", breaker.State())
	}
	if _, err := breaker.Acquire(); !errors.Is(err, ErrOpen) {
		t.Fatalf("open Acquire() error = %v", err)
	}

	now = now.Add(2 * time.Minute)
	firstProbe, err := breaker.Acquire()
	if err != nil || breaker.State() != HalfOpen {
		t.Fatalf("half-open Acquire() = %v, state = %s", err, breaker.State())
	}
	if _, err := breaker.Acquire(); !errors.Is(err, ErrOpen) {
		t.Fatalf("probe limit error = %v", err)
	}
	firstProbe.Record(true)
	if breaker.State() != HalfOpen {
		t.Fatal("closed before success threshold")
	}
	secondProbe, _ := breaker.Acquire()
	secondProbe.Record(true)
	if breaker.State() != Closed {
		t.Fatalf("recovered state = %s", breaker.State())
	}
	permit, _ := breaker.Acquire()
	permit.Record(true)
	permit.Record(false)
	if breaker.State() != Closed {
		t.Fatal("duplicate Record changed state")
	}
}

func TestBreakerHalfOpenFailureReopens(t *testing.T) {
	breaker, _ := New(Options{FailureThreshold: 1, OpenTimeout: time.Second})
	now := time.Now()
	breaker.now = func() time.Time { return now }
	permit, _ := breaker.Acquire()
	permit.Record(false)
	now = now.Add(2 * time.Second)
	probe, _ := breaker.Acquire()
	probe.Record(false)
	if breaker.State() != Open {
		t.Fatalf("state = %s", breaker.State())
	}
	if _, err := breaker.Acquire(); !errors.Is(err, ErrOpen) {
		t.Fatalf("reopened Acquire() error = %v", err)
	}
}

func TestBreakerIgnoresStalePermit(t *testing.T) {
	breaker, _ := New(Options{FailureThreshold: 1, SuccessThreshold: 1, OpenTimeout: time.Second})
	now := time.Now()
	breaker.now = func() time.Time { return now }
	stale, _ := breaker.Acquire()
	failing, _ := breaker.Acquire()
	failing.Record(false)
	now = now.Add(2 * time.Second)
	probe, _ := breaker.Acquire()
	stale.Record(true)
	if breaker.State() != HalfOpen {
		t.Fatal("stale success changed half-open state")
	}
	probe.Record(true)
	if breaker.State() != Closed {
		t.Fatalf("state = %s", breaker.State())
	}
}

func TestBreakerSuccessResetsFailures(t *testing.T) {
	breaker, _ := New(Options{FailureThreshold: 2})
	first, _ := breaker.Acquire()
	first.Record(false)
	second, _ := breaker.Acquire()
	second.Record(true)
	third, _ := breaker.Acquire()
	third.Record(false)
	if breaker.State() != Closed {
		t.Fatal("consecutive failure count was not reset")
	}
	fourth, _ := breaker.Acquire()
	fourth.Record(false)
	if breaker.State() != Open {
		t.Fatal("breaker did not open after new consecutive failures")
	}
}

func TestBreakerDiscardReleasesProbeWithoutRecovery(t *testing.T) {
	breaker, _ := New(Options{FailureThreshold: 1, SuccessThreshold: 1, OpenTimeout: time.Second})
	now := time.Now()
	breaker.now = func() time.Time { return now }
	permit, _ := breaker.Acquire()
	permit.Record(false)
	now = now.Add(2 * time.Second)
	probe, _ := breaker.Acquire()
	probe.Discard()
	if breaker.State() != HalfOpen {
		t.Fatal("discard changed half-open state")
	}
	next, err := breaker.Acquire()
	if err != nil {
		t.Fatalf("Acquire() after discard error = %v", err)
	}
	next.Record(true)
}

func TestNewValidatesOptions(t *testing.T) {
	if _, err := New(Options{FailureThreshold: -1}); err == nil {
		t.Fatal("expected negative option error")
	}
}
