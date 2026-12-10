package rapidgo

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/config"
)

type fakeComp struct {
	name    string
	started bool
	stopped bool

	mu      *sync.Mutex // 与测试主 goroutine 共享
	events  *[]string
	fail    bool
	stopErr error
}

func (f *fakeComp) Name() string { return f.name }

func (f *fakeComp) Start(ctx context.Context) error {
	if f.fail {
		return errors.New("boom")
	}
	f.mu.Lock()
	f.started = true
	*f.events = append(*f.events, "start:"+f.name)
	f.mu.Unlock()
	return nil
}

func (f *fakeComp) Stop(ctx context.Context) error {
	f.mu.Lock()
	f.stopped = true
	*f.events = append(*f.events, "stop:"+f.name)
	f.mu.Unlock()
	return f.stopErr
}

func TestAppLifecycle(t *testing.T) {
	var events []string
	var mu sync.Mutex

	newComp := func(name string) *fakeComp {
		return &fakeComp{name: name, events: &events, mu: &mu}
	}

	cfg := defaultTestConfig()
	a, err := New(WithConfig(cfg), WithLogger(slog.Default()), WithShutdownTimeout(2*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	ca, cb := newComp("a"), newComp("b")
	a.Register(ca, cb)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()

	// 等待组件启动完成。
	deadline := time.After(2 * time.Second)
	for {
		mu.Lock()
		n := len(events)
		mu.Unlock()
		if n >= 2 {
			break
		}
		select {
		case <-deadline:
			t.Fatal("components did not start in time")
		default:
			time.Sleep(5 * time.Millisecond)
		}
	}

	if !ca.started || !cb.started {
		t.Fatal("components should be started")
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run returned error: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Run did not return after cancel")
	}

	mu.Lock()
	defer mu.Unlock()
	if len(events) != 4 {
		t.Fatalf("unexpected events: %v", events)
	}
	// 启动顺序 a,b；停止顺序 b,a。
	want := []string{"start:a", "start:b", "stop:b", "stop:a"}
	for i, w := range want {
		if events[i] != w {
			t.Fatalf("event[%d]=%s, want %s (all: %v)", i, events[i], w, events)
		}
	}
}

func TestStartFailureRollback(t *testing.T) {
	var events []string
	var mu sync.Mutex
	ok := &fakeComp{name: "ok", events: &events, mu: &mu}
	bad := &fakeComp{name: "bad", events: &events, mu: &mu, fail: true}

	a, err := New(WithConfig(defaultTestConfig()))
	if err != nil {
		t.Fatal(err)
	}
	a.Register(ok, bad)
	err = a.Run(context.Background())
	if err == nil {
		t.Fatal("expected start error")
	}
	if !ok.stopped {
		t.Fatal("already-started component should be stopped on rollback")
	}
}

func TestRegisterNilSkipped(t *testing.T) {
	a, _ := New(WithConfig(defaultTestConfig()))
	a.Register(nil)
	if len(a.comps) != 0 {
		t.Fatal("nil components should be skipped")
	}
}

func TestShutdownAggregatesErrorsAndContinues(t *testing.T) {
	var events []string
	var mu sync.Mutex
	errA := errors.New("database stop failed")
	errB := errors.New("cache stop failed")
	ca := &fakeComp{name: "db", events: &events, mu: &mu, stopErr: errA}
	cb := &fakeComp{name: "cache", events: &events, mu: &mu, stopErr: errB}
	cc := &fakeComp{name: "http", events: &events, mu: &mu}
	a, err := New(WithConfig(defaultTestConfig()))
	if err != nil {
		t.Fatal(err)
	}
	a.started = []Component{ca, cb, cc}

	err = a.Shutdown(context.Background())
	if !errors.Is(err, errA) || !errors.Is(err, errB) {
		t.Fatalf("Shutdown() error = %v, want both component causes", err)
	}
	if !strings.Contains(err.Error(), "component db") || !strings.Contains(err.Error(), "component cache") {
		t.Fatalf("Shutdown() error lacks component names: %v", err)
	}
	want := []string{"stop:http", "stop:cache", "stop:db"}
	if len(events) != len(want) {
		t.Fatalf("events = %v", events)
	}
	for i := range want {
		if events[i] != want[i] {
			t.Fatalf("events = %v, want %v", events, want)
		}
	}
	if len(a.started) != 0 {
		t.Fatal("started components should be cleared after shutdown")
	}
	if err := a.Shutdown(context.Background()); err != nil {
		t.Fatalf("repeated Shutdown() = %v", err)
	}
}

func TestStartFailureReportsRollbackError(t *testing.T) {
	var events []string
	var mu sync.Mutex
	cleanupErr := errors.New("cleanup failed")
	ok := &fakeComp{name: "ok", events: &events, mu: &mu, stopErr: cleanupErr}
	bad := &fakeComp{name: "bad", events: &events, mu: &mu, fail: true}
	a, err := New(WithConfig(defaultTestConfig()))
	if err != nil {
		t.Fatal(err)
	}
	a.Register(ok, bad)
	err = a.Run(context.Background())
	if !errors.Is(err, cleanupErr) || !strings.Contains(err.Error(), "component bad start") || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("start/rollback error = %v", err)
	}
	if !ok.stopped {
		t.Fatal("started component should be stopped on rollback")
	}
}

func defaultTestConfig() *config.Config {
	cfg := config.Default()
	cfg.Log.Level = "error" // 静音测试日志
	cfg.Log.Format = "json"
	return cfg
}
