package ratelimit

import (
	"testing"
	"time"
)

func TestTokenBucket(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	limiter := NewLimiter(1, 2)
	limiter.last = now
	if !limiter.AllowN(now, 1) || !limiter.AllowN(now, 1) {
		t.Fatal("initial burst should allow 2")
	}
	if limiter.AllowN(now, 1) {
		t.Fatal("third request should be denied")
	}
	if !limiter.AllowN(now.Add(time.Second), 1) {
		t.Fatal("one token should refill after 1s")
	}
	if limiter.AllowN(now.Add(time.Second), 1) {
		t.Fatal("only one token should refill")
	}
	if !limiter.AllowN(now.Add(3*time.Second), 2) {
		t.Fatal("two tokens should refill after 2s")
	}
	if limiter.AllowN(now.Add(3*time.Second), 1) {
		t.Fatal("burst should be exhausted")
	}
	if !limiter.AllowN(now, 0) {
		t.Fatal("zero cost should be allowed")
	}
}

func TestInfAndSetters(t *testing.T) {
	limiter := NewLimiter(Inf, 1)
	for i := 0; i < 100; i++ {
		if !limiter.Allow() {
			t.Fatal("Inf should always allow")
		}
	}
	limiter = NewLimiter(1, 1)
	limiter.SetBurst(3)
	if limiter.Burst() != 3 || limiter.Limit() != 1 {
		t.Fatalf("setters = %v %v", limiter.Burst(), limiter.Limit())
	}
	limiter.SetLimit(10)
	if limiter.Limit() != 10 {
		t.Fatal("limit not set")
	}
	if got := limiter.ReserveN(time.Now(), 100); got == 0 {
		t.Fatal("reserve should return positive wait")
	}
	if Every(0) != Inf || Every(time.Second) != 1 {
		t.Fatalf("every = %v %v", Every(0), Every(time.Second))
	}
}
