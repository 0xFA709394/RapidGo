package retryafter

import (
	"net/http"
	"testing"
	"time"
)

func TestParse(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if got := Parse("3", now); got != 3*time.Second {
		t.Fatalf("seconds = %v", got)
	}
	if got := Parse(now.Add(5*time.Second).Format(http.TimeFormat), now); got != 5*time.Second {
		t.Fatalf("date = %v", got)
	}
	for _, value := range []string{"", "0", "-1", "bad", now.Add(-time.Second).Format(http.TimeFormat)} {
		if got := Parse(value, now); got != 0 {
			t.Fatalf("Parse(%q) = %v", value, got)
		}
	}
}
