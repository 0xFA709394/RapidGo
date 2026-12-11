package audit

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"

	"github.com/rapidgo/rapidgo/httpx/middleware"
	"github.com/rapidgo/rapidgo/storage"
)

type fakeStore struct {
	mu      sync.Mutex
	entries []middleware.AuditEntry
	fail    atomic.Int32
	writeCh chan int
}

func (s *fakeStore) Write(_ context.Context, entries []middleware.AuditEntry) error {
	if s.fail.Add(-1) >= 0 {
		return errors.New("write failed")
	}
	s.mu.Lock()
	s.entries = append(s.entries, entries...)
	count := len(s.entries)
	s.mu.Unlock()
	if s.writeCh != nil {
		s.writeCh <- count
	}
	return nil
}

func (s *fakeStore) len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.entries)
}

func testSink(t *testing.T, store Store, opts SinkOptions) *Sink {
	t.Helper()
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	sink, err := NewSink(store, opts)
	if err != nil {
		t.Fatal(err)
	}
	return sink
}

func entry(user string) middleware.AuditEntry {
	return middleware.AuditEntry{
		Time: time.Now().UTC(), UserID: user, Method: "POST", Path: "/admin/users", Status: 201,
	}
}

func TestSinkBatchesAndFlushesOnStop(t *testing.T) {
	store := &fakeStore{}
	sink := testSink(t, store, SinkOptions{QueueSize: 10, BatchSize: 2, FlushInterval: 10 * time.Millisecond})
	ctx := context.Background()
	if err := sink.Start(ctx); err != nil {
		t.Fatal(err)
	}
	handler := sink.Handler()
	for i := 0; i < 5; i++ {
		handler(ctx, entry("alice"))
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) && store.len() < 4 {
		time.Sleep(5 * time.Millisecond)
	}
	if err := sink.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if store.len() != 5 {
		t.Fatalf("stored = %d", store.len())
	}
	if err := sink.Stop(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestSinkQueueDrop(t *testing.T) {
	store := &fakeStore{}
	sink := testSink(t, store, SinkOptions{QueueSize: 1, BatchSize: 10, FlushInterval: time.Hour})
	handler := sink.Handler()
	handler(context.Background(), entry("a"))
	handler(context.Background(), entry("b"))
	if sink.Dropped() != 1 {
		t.Fatalf("dropped = %d", sink.Dropped())
	}
	if err := sink.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := sink.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if store.len() != 1 {
		t.Fatalf("stored = %d", store.len())
	}
}

func TestSinkRetriesWrite(t *testing.T) {
	store := &fakeStore{}
	store.fail.Store(1)
	sink := testSink(t, store, SinkOptions{
		QueueSize: 10, BatchSize: 1, FlushInterval: time.Hour,
		MaxRetries: 2, RetryBackoff: time.Millisecond,
	})
	if err := sink.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	sink.Handler()(context.Background(), entry("a"))
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) && store.len() == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	if err := sink.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if store.len() != 1 {
		t.Fatalf("stored = %d (retry failed)", store.len())
	}
}

func TestSinkValidation(t *testing.T) {
	if _, err := NewSink(nil, SinkOptions{}); err == nil {
		t.Fatal("nil store should fail")
	}
	if _, err := NewSink(&fakeStore{}, SinkOptions{MaxRetries: -1}); err == nil {
		t.Fatal("negative retries should fail")
	}
	sink := testSink(t, &fakeStore{}, SinkOptions{QueueSize: 1, BatchSize: 1, FlushInterval: time.Hour})
	if err := sink.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := sink.Start(context.Background()); err == nil {
		t.Fatal("double start should fail")
	}
	if err := sink.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestGormStoreWriteAndList(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "audit.db")), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	store, err := NewGormStore(db)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AutoMigrate(); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	entries := []middleware.AuditEntry{
		{Time: now.Add(-time.Hour), UserID: "alice", TenantID: "t1", Roles: []string{"admin"}, Method: "POST", Path: "/admin/users", Status: 201, DurationMS: 12, ClientIP: "1.1.1.1", RequestID: "r1"},
		{Time: now, UserID: "bob", Method: "DELETE", Path: "/admin/users/1", Status: 403, RequestID: "r2"},
	}
	if err := store.Write(context.Background(), entries); err != nil {
		t.Fatal(err)
	}
	records, total, err := store.List(context.Background(), Filter{UserID: "alice"})
	if err != nil || total != 1 || len(records) != 1 || records[0].Roles != `["admin"]` || records[0].DurationMS != 12 {
		t.Fatalf("list alice = %+v %d %v", records, total, err)
	}
	status := 403
	records, total, err = store.List(context.Background(), Filter{Status: &status})
	if err != nil || total != 1 || len(records) != 1 || records[0].UserID != "bob" {
		t.Fatalf("list status = %+v %d %v", records, total, err)
	}
	records, total, err = store.List(context.Background(), Filter{PathPrefix: "/admin/users/", Limit: 10})
	if err != nil || total != 1 || len(records) != 1 || records[0].RequestID != "r2" {
		t.Fatalf("list prefix = %+v %d %v", records, total, err)
	}
	since := now.Add(-30 * time.Minute)
	records, total, err = store.List(context.Background(), Filter{Since: &since})
	if err != nil || total != 1 || records[0].UserID != "bob" {
		t.Fatalf("list since = %+v %d %v", records, total, err)
	}
}

func TestGormStoreValidation(t *testing.T) {
	if _, err := NewGormStore(nil); err == nil {
		t.Fatal("nil db should fail")
	}
	var store *GormStore
	if err := store.Write(context.Background(), nil); err == nil {
		t.Fatal("nil store should fail")
	}
}

func TestGormStorePurgeBefore(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "audit.db")), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	store, err := NewGormStore(db)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AutoMigrate(); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for i := 0; i < 3; i++ {
		if err := db.Create(&Record{CreatedAt: now.Add(-48 * time.Hour), Method: "POST", Path: "/old", Status: 200}).Error; err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 2; i++ {
		if err := db.Create(&Record{CreatedAt: now.Add(-time.Hour), Method: "POST", Path: "/new", Status: 200}).Error; err != nil {
			t.Fatal(err)
		}
	}
	cutoff := now.Add(-24 * time.Hour)
	deleted, err := store.PurgeBefore(context.Background(), cutoff, 2)
	if err != nil || deleted != 2 {
		t.Fatalf("first purge = %d %v", deleted, err)
	}
	deleted, err = store.PurgeBefore(context.Background(), cutoff, 2)
	if err != nil || deleted != 1 {
		t.Fatalf("second purge = %d %v", deleted, err)
	}
	var remaining int64
	if err := db.Model(&Record{}).Count(&remaining).Error; err != nil || remaining != 2 {
		t.Fatalf("remaining = %d %v", remaining, err)
	}
	if _, err := store.PurgeBefore(context.Background(), time.Time{}, 10); err == nil {
		t.Fatal("zero cutoff should fail")
	}
}

func TestGormStoreArchive(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "audit.db")), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	store, err := NewGormStore(db)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AutoMigrate(); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for i := 0; i < 3; i++ {
		if err := db.Create(&Record{CreatedAt: now.Add(-48 * time.Hour), Method: "POST", Path: "/old", Status: 200}).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Create(&Record{CreatedAt: now.Add(-time.Hour), Method: "POST", Path: "/new", Status: 200}).Error; err != nil {
		t.Fatal(err)
	}
	target, err := storage.NewLocal(storage.LocalOptions{Root: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	archived, err := store.Archive(context.Background(), target, "audit/", now.Add(-24*time.Hour), 2)
	if err != nil || archived != 3 {
		t.Fatalf("archive = %d %v", archived, err)
	}
	objects, err := target.List(context.Background(), storage.ListOptions{Prefix: "audit/"})
	if err != nil || len(objects) != 4 {
		t.Fatalf("objects = %+v %v", objects, err)
	}
	lines := 0
	for _, object := range objects {
		if strings.HasSuffix(object.Key, ".sha256") {
			continue
		}
		reader, _, err := target.Get(context.Background(), object.Key)
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(reader)
		_ = reader.Close()
		if err != nil {
			t.Fatal(err)
		}
		lines += strings.Count(string(data), "\n")
	}
	if lines != 3 {
		t.Fatalf("archived lines = %d", lines)
	}
	var remaining int64
	if err := db.Model(&Record{}).Count(&remaining).Error; err != nil || remaining != 1 {
		t.Fatalf("remaining = %d %v", remaining, err)
	}
	archived, err = store.Archive(context.Background(), target, "audit/", now.Add(-24*time.Hour), 2)
	if err != nil || archived != 0 {
		t.Fatalf("second archive = %d %v", archived, err)
	}
}
