package uploads

import (
	"context"
	"io"
	"log/slog"
	"os"
	"testing"
	"time"
)

func TestManagerCleanup(t *testing.T) {
	manager, sessions, _ := setup(t, Options{ChunkSize: 4, TTL: 10 * time.Millisecond})
	view, err := manager.Create(context.Background(), CreateRequest{Size: 4})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	cleaned, err := manager.Cleanup(context.Background())
	if err != nil || cleaned != 1 {
		t.Fatalf("cleanup = %d, %v", cleaned, err)
	}
	if sessions.Len() != 0 {
		t.Fatalf("sessions = %d", sessions.Len())
	}
	if _, err := os.Stat(manager.sessionDir(view.ID)); !os.IsNotExist(err) {
		t.Fatalf("session dir exists: %v", err)
	}
}

func TestJanitor(t *testing.T) {
	manager, sessions, _ := setup(t, Options{ChunkSize: 4, TTL: 10 * time.Millisecond})
	janitor, err := NewJanitor(manager, 5*time.Millisecond, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Create(context.Background(), CreateRequest{Size: 4}); err != nil {
		t.Fatal(err)
	}
	if err := janitor.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer janitor.Stop(context.Background())
	if err := janitor.Start(context.Background()); err == nil {
		t.Fatal("double start should fail")
	}
	eventuallyCleanup(t, time.Second, func() bool { return sessions.Len() == 0 })
	if err := janitor.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := janitor.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := NewJanitor(nil, time.Second, nil); err == nil {
		t.Fatal("nil manager should fail")
	}
}

func eventuallyCleanup(t *testing.T, timeout time.Duration, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("condition not met before timeout")
}
