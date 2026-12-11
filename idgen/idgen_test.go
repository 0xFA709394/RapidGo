package idgen

import (
	"errors"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestSnowflakeGenerateAndParse(t *testing.T) {
	now := time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC)
	s, err := NewSnowflake(7, WithClock(func() time.Time { return now }))
	if err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for i := 0; i < 5; i++ {
		id, err := s.Next()
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	for i := 1; i < len(ids); i++ {
		if ids[i] <= ids[i-1] {
			t.Fatalf("ids not increasing: %v", ids)
		}
	}
	parts, err := s.Parse(ids[0])
	if err != nil {
		t.Fatal(err)
	}
	if parts.NodeID != 7 || parts.Sequence != 0 || !parts.Timestamp.Equal(now) {
		t.Fatalf("parts = %+v", parts)
	}
	parts, _ = s.Parse(ids[4])
	if parts.Sequence != 4 {
		t.Fatalf("sequence = %d", parts.Sequence)
	}
	str, err := s.NextString()
	if err != nil {
		t.Fatal(err)
	}
	if str == "" {
		t.Fatal("empty string id")
	}
	if _, err := s.Parse(0); err == nil {
		t.Fatal("zero id should fail")
	}
}

func TestSnowflakeConcurrentUnique(t *testing.T) {
	s, err := NewSnowflake(3)
	if err != nil {
		t.Fatal(err)
	}
	const goroutines, per = 32, 100
	results := make(chan int64, goroutines*per)
	var wg sync.WaitGroup
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < per; j++ {
				id, err := s.Next()
				if err != nil {
					t.Errorf("next: %v", err)
					return
				}
				results <- id
			}
		}()
	}
	wg.Wait()
	close(results)
	seen := map[int64]bool{}
	for id := range results {
		if seen[id] {
			t.Fatalf("duplicate id %d", id)
		}
		seen[id] = true
	}
	if len(seen) != goroutines*per {
		t.Fatalf("ids = %d", len(seen))
	}
}

func TestSnowflakeClockRollback(t *testing.T) {
	now := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	clock := now
	s, err := NewSnowflake(1, WithClock(func() time.Time { return clock }), WithRollbackTolerance(5*time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	first, err := s.Next()
	if err != nil {
		t.Fatal(err)
	}
	clock = now.Add(-time.Millisecond) // 容忍窗口内
	second, err := s.Next()
	if err != nil {
		t.Fatal(err)
	}
	if second <= first {
		t.Fatalf("ids not monotonic after small rollback: %d <= %d", second, first)
	}
	clock = now.Add(-time.Second) // 超出容忍窗口
	if _, err := s.Next(); !errors.Is(err, ErrClockRollback) {
		t.Fatalf("rollback error = %v", err)
	}
}

func TestSnowflakeValidation(t *testing.T) {
	if _, err := NewSnowflake(-1); err == nil {
		t.Fatal("negative node should fail")
	}
	if _, err := NewSnowflake(1024); err == nil {
		t.Fatal("node > 1023 should fail")
	}
	future := time.Now().Add(24 * time.Hour)
	if _, err := NewSnowflake(0, WithEpoch(future)); err == nil {
		t.Fatal("future epoch should fail")
	}
	if _, err := NewSnowflake(0, WithRollbackTolerance(-time.Second)); err == nil {
		t.Fatal("negative tolerance should fail")
	}
	if _, err := NewSnowflake(0, WithEpoch(time.Time{})); err == nil {
		t.Fatal("zero epoch should fail")
	}
}

func TestSnowflakeTimestampExhausted(t *testing.T) {
	epoch := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	now := epoch.Add((1 << 41) * time.Millisecond)
	s, err := NewSnowflake(0, WithEpoch(epoch), WithClock(func() time.Time { return now }))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Next(); !errors.Is(err, ErrTimestampExhausted) {
		t.Fatalf("error = %v", err)
	}
}

func TestSnowflakeSequenceOverflow(t *testing.T) {
	now := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	var clockMs atomic.Int64
	clockMs.Store(now.UnixMilli())
	s, err := NewSnowflake(0, WithClock(func() time.Time { return time.UnixMilli(clockMs.Load()).UTC() }))
	if err != nil {
		t.Fatal(err)
	}
	var last int64
	for i := 0; i <= maxSequence; i++ {
		id, err := s.Next()
		if err != nil {
			t.Fatal(err)
		}
		last = id
	}
	// 同一毫秒序列耗尽后，必须等待时钟前进，不能回绕产生重复 ID。
	go func() {
		time.Sleep(time.Millisecond)
		clockMs.Store(now.Add(2 * time.Millisecond).UnixMilli())
	}()
	next, err := s.Next()
	if err != nil {
		t.Fatal(err)
	}
	if next <= last {
		t.Fatalf("overflow id not increasing: %d <= %d", next, last)
	}
	parts, _ := s.Parse(next)
	if parts.Sequence != 0 {
		t.Fatalf("sequence = %d", parts.Sequence)
	}
}

func TestULID(t *testing.T) {
	at := time.Date(2024, 2, 3, 4, 5, 6, 789*int(time.Millisecond), time.UTC)
	id, err := NewULIDAt(at)
	if err != nil {
		t.Fatal(err)
	}
	if len(id) != 26 || id[0] > '7' {
		t.Fatalf("ulid = %q", id)
	}
	info, err := ParseULID(id)
	if err != nil {
		t.Fatal(err)
	}
	if !info.Timestamp.Equal(time.UnixMilli(at.UnixMilli()).UTC()) {
		t.Fatalf("timestamp = %v, want %v", info.Timestamp, at)
	}
	other, _ := NewULIDAt(at)
	if other == id {
		t.Fatal("two ULIDs should differ")
	}
	// 小写与 Crockford 别名可解析。
	if _, err := ParseULID(strings.ToLower(id)); err != nil {
		t.Fatalf("lowercase ulid: %v", err)
	}
	aliased := strings.ReplaceAll(id, "0", "O")
	aliased = strings.ReplaceAll(aliased, "1", "I")
	if _, err := ParseULID(aliased); err != nil {
		t.Fatalf("aliased ulid: %v", err)
	}
}

func TestULIDOrdering(t *testing.T) {
	base := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	var ids []string
	for i := 0; i < 100; i++ {
		id, err := NewULIDAt(base.Add(time.Duration(i) * time.Millisecond))
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	shuffled := append([]string(nil), ids...)
	sort.Slice(shuffled, func(i, j int) bool { return shuffled[i] < shuffled[j] })
	for i := range ids {
		if ids[i] != shuffled[i] {
			t.Fatalf("ulid order mismatch at %d", i)
		}
	}
}

func TestULIDInvalid(t *testing.T) {
	for _, value := range []string{"", "short", strings.Repeat("Z", 26), "0000000000000000000000000!"} {
		if _, err := ParseULID(value); err == nil {
			t.Fatalf("invalid ulid %q should fail", value)
		}
	}
	if _, err := NewULIDAt(time.Unix(-1, 0)); err == nil {
		t.Fatal("negative timestamp should fail")
	}
}

func TestRandomString(t *testing.T) {
	got, err := RandomString(64, "ab")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 64 || strings.Trim(got, "ab") != "" {
		t.Fatalf("random = %q", got)
	}
	got, err = RandomString(32, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 32 {
		t.Fatalf("length = %d", len(got))
	}
	for _, length := range []int{0, -1, 1025} {
		if _, err := RandomString(length, "ab"); err == nil {
			t.Fatalf("length %d should fail", length)
		}
	}
	if _, err := RandomString(4, "aaa"); err == nil {
		t.Fatal("single-character alphabet should fail")
	}
	if _, err := RandomString(4, "aba"); err != nil {
		t.Fatalf("duplicate alphabet should be deduped: %v", err)
	}
}

func TestConcurrentULID(t *testing.T) {
	const n = 200
	results := make(chan string, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			id, err := NewULID()
			if err != nil {
				t.Errorf("ulid: %v", err)
				return
			}
			results <- id
		}()
	}
	wg.Wait()
	close(results)
	seen := map[string]bool{}
	for id := range results {
		if seen[id] {
			t.Fatalf("duplicate ulid %s", id)
		}
		seen[id] = true
	}
}
