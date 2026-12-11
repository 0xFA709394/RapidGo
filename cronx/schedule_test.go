package cronx

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

func nextFor(t *testing.T, spec string, now time.Time) time.Time {
	t.Helper()
	schedule, err := parseSchedule(spec)
	if err != nil {
		t.Fatal(err)
	}
	next := schedule.next(now)
	if next.IsZero() {
		t.Fatalf("%s produced zero next", spec)
	}
	return next
}

func TestCronScheduleNext(t *testing.T) {
	now := time.Date(2026, 1, 1, 10, 30, 15, 0, time.UTC)
	cases := []struct {
		spec string
		want time.Time
	}{
		{"*/5 * * * *", time.Date(2026, 1, 1, 10, 35, 0, 0, time.UTC)},
		{"0 12 * * *", time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)},
		{"0 0 1 * *", time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)},
		{"0 0 * * MON", time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)},
		{"@hourly", time.Date(2026, 1, 1, 11, 0, 0, 0, time.UTC)},
		{"@daily", time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)},
		{"0 0 * * 7", time.Date(2026, 1, 4, 0, 0, 0, 0, time.UTC)},
	}
	for _, tc := range cases {
		if got := nextFor(t, tc.spec, now); !got.Equal(tc.want) {
			t.Fatalf("%s: got %s want %s", tc.spec, got, tc.want)
		}
	}
	every := nextFor(t, "@every 1s", now)
	if !every.Equal(now.Add(time.Second)) {
		t.Fatalf("@every = %s", every)
	}
	// 0-7 覆盖全部星期，且 7 映射到周日。
	if got := nextFor(t, "0 0 * * 0-7", now); !got.Equal(time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("0-7 = %s", got)
	}
	// 时区遵循 now 的位置。
	loc, _ := time.LoadLocation("Asia/Shanghai")
	localNow := time.Date(2026, 1, 1, 10, 30, 0, 0, loc)
	if got := nextFor(t, "0 12 * * *", localNow); got.Location() != loc || got.Hour() != 12 {
		t.Fatalf("localized = %s %s", got, got.Location())
	}
}

func TestCronScheduleDescriptorsAndErrors(t *testing.T) {
	if _, err := parseSchedule("@weekly"); err != nil {
		t.Fatal(err)
	}
	for _, spec := range []string{"", "* * *", "60 * * * *", "*/0 * * * *", "* 24 * * *", "* * * 13 *", "@every 0s", "@every bad", "@sometimes"} {
		if _, err := parseSchedule(spec); err == nil {
			t.Fatalf("spec %q should fail", spec)
		}
	}
}

func TestInternalSchedulerRunsEvery(t *testing.T) {
	scheduler := newScheduler(time.UTC, nil)
	schedule, err := parseSchedule("@every 20ms")
	if err != nil {
		t.Fatal(err)
	}
	var runs atomic.Int32
	scheduler.add(schedule, func() { runs.Add(1) })
	scheduler.start()
	time.Sleep(120 * time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := scheduler.stopAndWait(ctx); err != nil {
		t.Fatal(err)
	}
	if runs.Load() < 2 {
		t.Fatalf("runs = %d", runs.Load())
	}
}
