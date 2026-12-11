package securityevents

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"

	"github.com/rapidgo/rapidgo/httpx/middleware"
	"github.com/rapidgo/rapidgo/metrics"
	"github.com/rapidgo/rapidgo/storage"
)

func TestGormStore(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "events.db")), &gorm.Config{})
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
	events := []middleware.SecurityEvent{
		{Time: time.Now().UTC(), Reason: "forbidden", UserID: "u1", Status: 403, Path: "GET /admin"},
		{Time: time.Now().UTC(), Reason: "rate_limited", ClientIP: "1.2.3.4", Status: 429, Path: "POST /login"},
	}
	if err := store.Write(context.Background(), events); err != nil {
		t.Fatal(err)
	}
	var count int64
	if err := db.Model(&Record{}).Count(&count).Error; err != nil || count != 2 {
		t.Fatalf("count = %d %v", count, err)
	}
	var record Record
	if err := db.First(&record, "reason = ?", "forbidden").Error; err != nil || record.UserID != "u1" || record.Status != 403 {
		t.Fatalf("record = %+v %v", record, err)
	}
	if _, err := NewGormStore(nil); err == nil {
		t.Fatal("nil db should fail")
	}
}

func TestGormStorePurgeBefore(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "events.db")), &gorm.Config{})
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
		if err := db.Create(&Record{CreatedAt: now.Add(-48 * time.Hour), Reason: "forbidden", Status: 403}).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Create(&Record{CreatedAt: now.Add(-time.Hour), Reason: "forbidden", Status: 403}).Error; err != nil {
		t.Fatal(err)
	}
	deleted, err := store.PurgeBefore(context.Background(), now.Add(-24*time.Hour), 2)
	if err != nil || deleted != 2 {
		t.Fatalf("first purge = %d %v", deleted, err)
	}
	deleted, err = store.PurgeBefore(context.Background(), now.Add(-24*time.Hour), 2)
	if err != nil || deleted != 1 {
		t.Fatalf("second purge = %d %v", deleted, err)
	}
	var remaining int64
	if err := db.Model(&Record{}).Count(&remaining).Error; err != nil || remaining != 1 {
		t.Fatalf("remaining = %d %v", remaining, err)
	}
	if _, err := store.PurgeBefore(context.Background(), time.Time{}, 10); err == nil {
		t.Fatal("zero cutoff should fail")
	}
}

func TestGormStoreArchive(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "events.db")), &gorm.Config{})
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
		if err := db.Create(&Record{CreatedAt: now.Add(-48 * time.Hour), Reason: "forbidden", Status: 403}).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Create(&Record{CreatedAt: now.Add(-time.Hour), Reason: "forbidden", Status: 403}).Error; err != nil {
		t.Fatal(err)
	}
	target, err := storage.NewLocal(storage.LocalOptions{Root: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	archived, err := store.Archive(context.Background(), target, "security-events/", now.Add(-24*time.Hour), 2)
	if err != nil || archived != 3 {
		t.Fatalf("archive = %d %v", archived, err)
	}
	objects, err := target.List(context.Background(), storage.ListOptions{Prefix: "security-events/"})
	if err != nil || len(objects) != 4 {
		t.Fatalf("objects = %+v %v", objects, err)
	}
	var remaining int64
	if err := db.Model(&Record{}).Count(&remaining).Error; err != nil || remaining != 1 {
		t.Fatalf("remaining = %d %v", remaining, err)
	}
	archived, err = store.Archive(context.Background(), target, "security-events/", now.Add(-24*time.Hour), 2)
	if err != nil || archived != 0 {
		t.Fatalf("second archive = %d %v", archived, err)
	}
}

func TestGormStoreList(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "events.db")), &gorm.Config{})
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
	events := []middleware.SecurityEvent{
		{Time: now.Add(-2 * time.Minute), Reason: "forbidden", UserID: "alice", Status: 403, Path: "GET /admin/users"},
		{Time: now.Add(-time.Minute), Reason: "rate_limited", ClientIP: "1.2.3.4", Status: 429, Path: "POST /login"},
		{Time: now, Reason: "forbidden", UserID: "bob", Status: 403, Path: "GET /admin/orders"},
	}
	if err := store.Write(context.Background(), events); err != nil {
		t.Fatal(err)
	}
	status := 403
	records, total, err := store.List(context.Background(), Filter{Reason: "forbidden", Status: &status, Limit: 1})
	if err != nil || total != 2 || len(records) != 1 || records[0].UserID != "bob" {
		t.Fatalf("list = %+v total=%d err=%v", records, total, err)
	}
	records, total, err = store.List(context.Background(), Filter{PathPrefix: "GET /admin", Offset: 1, Limit: 10})
	if err != nil || total != 2 || len(records) != 1 || records[0].UserID != "alice" {
		t.Fatalf("path list = %+v total=%d err=%v", records, total, err)
	}
	if _, _, err := store.List(context.Background(), Filter{RequestID: "missing"}); err != nil {
		t.Fatal(err)
	}
}

func TestGormStoreExportNDJSON(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "events.db")), &gorm.Config{})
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
	if err := store.Write(context.Background(), []middleware.SecurityEvent{
		{Time: now.Add(-2 * time.Minute), Reason: "forbidden", UserID: "alice", Status: 403},
		{Time: now.Add(-time.Minute), Reason: "rate_limited", Status: 429},
		{Time: now, Reason: "forbidden", UserID: "bob", Status: 403},
	}); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	count, err := store.ExportNDJSON(context.Background(), Filter{Reason: "forbidden", MaxRecords: 1}, &buf, 1)
	if err != nil || count != 1 {
		t.Fatalf("export = %d %v", count, err)
	}
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 1 {
		t.Fatalf("lines = %d: %s", len(lines), buf.String())
	}
	var first Record
	if err := json.Unmarshal([]byte(lines[0]), &first); err != nil {
		t.Fatal(err)
	}
	if first.UserID != "alice" {
		t.Fatalf("order = %s", first.UserID)
	}
}

func TestGormStoreExportCSV(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "events.db")), &gorm.Config{})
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
	if err := store.Write(context.Background(), []middleware.SecurityEvent{
		{Time: now.Add(-time.Minute), Reason: "forbidden", UserID: "alice", Status: 403, Path: "GET /admin"},
		{Time: now, Reason: "rate_limited", Status: 429, Path: "POST /login"},
	}); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	count, err := store.ExportCSV(context.Background(), Filter{Reason: "forbidden", MaxRecords: 1}, &buf, 1)
	if err != nil || count != 1 {
		t.Fatalf("export = %d %v", count, err)
	}
	rows, err := csv.NewReader(&buf).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || len(rows[0]) != 10 || rows[1][2] != "forbidden" || rows[1][3] != "alice" {
		t.Fatalf("rows = %+v", rows)
	}
}

func TestGormStoreGetAndCountByReason(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "events.db")), &gorm.Config{})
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
	if err := store.Write(context.Background(), []middleware.SecurityEvent{
		{Time: now.Add(-2 * time.Minute), Reason: "forbidden", Status: 403},
		{Time: now.Add(-time.Minute), Reason: "forbidden", Status: 403},
		{Time: now, Reason: "rate_limited", Status: 429},
	}); err != nil {
		t.Fatal(err)
	}
	var first Record
	if err := db.First(&first).Error; err != nil {
		t.Fatal(err)
	}
	got, err := store.Get(context.Background(), first.ID)
	if err != nil || got.ID != first.ID || got.Reason != "forbidden" {
		t.Fatalf("get = %+v %v", got, err)
	}
	if _, err := store.Get(context.Background(), 99999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing get error = %v", err)
	}
	counts, err := store.CountByReason(context.Background(), &now, nil)
	if err != nil || len(counts) != 1 || counts[0].Reason != "rate_limited" || counts[0].Count != 1 {
		t.Fatalf("counts = %+v %v", counts, err)
	}
	counts, err = store.CountByReason(context.Background(), nil, nil)
	if err != nil || len(counts) != 2 || counts[0].Reason != "forbidden" || counts[0].Count != 2 {
		t.Fatalf("all counts = %+v %v", counts, err)
	}
}

func TestGormStoreCountBy(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "events.db")), &gorm.Config{})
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
	if err := store.Write(context.Background(), []middleware.SecurityEvent{
		{Time: now.Add(-2 * time.Minute), Reason: "forbidden", TenantID: "t1", Status: 403},
		{Time: now.Add(-time.Minute), Reason: "forbidden", TenantID: "t1", Status: 403},
		{Time: now, Reason: "rate_limited", TenantID: "t2", Status: 429},
	}); err != nil {
		t.Fatal(err)
	}
	tenants, err := store.CountBy(context.Background(), "tenant_id", nil, nil)
	if err != nil || len(tenants) != 2 || tenants[0].Value != "t1" || tenants[0].Count != 2 {
		t.Fatalf("tenants = %+v %v", tenants, err)
	}
	statuses, err := store.CountBy(context.Background(), "status", nil, nil)
	if err != nil || len(statuses) != 2 {
		t.Fatalf("statuses = %+v %v", statuses, err)
	}
	if _, err := store.CountBy(context.Background(), "password", nil, nil); err == nil {
		t.Fatal("unsupported field should fail")
	}
}

func TestGormStoreExportObserver(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "events.db")), &gorm.Config{})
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
	if err := store.Write(context.Background(), []middleware.SecurityEvent{
		{Time: time.Now().UTC(), Reason: "forbidden", Status: 403},
	}); err != nil {
		t.Fatal(err)
	}
	var calls []struct {
		format string
		rows   int64
		err    error
	}
	store.SetExportObserver(func(format string, _ Filter, rows int64, err error) {
		calls = append(calls, struct {
			format string
			rows   int64
			err    error
		}{format, rows, err})
	})
	var buf bytes.Buffer
	if _, err := store.ExportNDJSON(context.Background(), Filter{}, &buf, 10); err != nil {
		t.Fatal(err)
	}
	buf.Reset()
	if _, err := store.ExportCSV(context.Background(), Filter{}, &buf, 10); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 2 || calls[0].format != "ndjson" || calls[1].format != "csv" || calls[0].rows != 1 || calls[1].rows != 1 {
		t.Fatalf("calls = %+v", calls)
	}
	if calls[0].err != nil || calls[1].err != nil {
		t.Fatalf("observer errors = %v/%v", calls[0].err, calls[1].err)
	}
}

func TestGormStoreExportCSVFormulaInjection(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "events.db")), &gorm.Config{})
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
	if err := store.Write(context.Background(), []middleware.SecurityEvent{
		{Time: time.Now().UTC(), Reason: "=cmd", UserID: "+user", Path: "@path", ClientIP: "-1", Status: 403},
	}); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if _, err := store.ExportCSV(context.Background(), Filter{}, &buf, 10); err != nil {
		t.Fatal(err)
	}
	rows, err := csv.NewReader(&buf).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows = %d", len(rows))
	}
	row := rows[1]
	if row[2] != "'=cmd" || row[3] != "'+user" || row[6] != "'@path" || row[8] != "'-1" {
		t.Fatalf("row = %+v", row)
	}
}

func TestGormStoreTrend(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "events.db")), &gorm.Config{})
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
	since := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := store.Write(context.Background(), []middleware.SecurityEvent{
		{Time: since.Add(10 * time.Second), Reason: "forbidden", Status: 403},
		{Time: since.Add(70 * time.Second), Reason: "forbidden", Status: 403},
		{Time: since.Add(190 * time.Second), Reason: "rate_limited", Status: 429},
	}); err != nil {
		t.Fatal(err)
	}
	points, err := store.Trend(context.Background(), since, since.Add(4*time.Minute), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if len(points) != 4 || points[0].Count != 1 || points[1].Count != 1 || points[2].Count != 0 || points[3].Count != 1 {
		t.Fatalf("points = %+v", points)
	}
	if points[0].Start != since {
		t.Fatalf("start = %v", points[0].Start)
	}
	if _, err := store.Trend(context.Background(), since, since, time.Minute); err == nil {
		t.Fatal("empty range should fail")
	}
	if _, err := store.Trend(context.Background(), since, since.Add(time.Minute), 0); err == nil {
		t.Fatal("zero step should fail")
	}
}

func TestGormStoreTrendBy(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "events.db")), &gorm.Config{})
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
	since := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := store.Write(context.Background(), []middleware.SecurityEvent{
		{Time: since.Add(10 * time.Second), Reason: "forbidden", Status: 403},
		{Time: since.Add(70 * time.Second), Reason: "forbidden", Status: 403},
		{Time: since.Add(190 * time.Second), Reason: "rate_limited", Status: 429},
	}); err != nil {
		t.Fatal(err)
	}
	series, err := store.TrendBy(context.Background(), "reason", since, since.Add(4*time.Minute), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if len(series) != 2 || series[0].Value != "forbidden" || series[1].Value != "rate_limited" {
		t.Fatalf("series = %+v", series)
	}
	if len(series[0].Points) != 4 || series[0].Points[0].Count != 1 || series[0].Points[1].Count != 1 ||
		series[0].Points[2].Count != 0 || series[1].Points[3].Count != 1 {
		t.Fatalf("points = %+v", series)
	}
	if _, err := store.TrendBy(context.Background(), "password", since, since.Add(time.Minute), time.Minute); err == nil {
		t.Fatal("unsupported field should fail")
	}
}

func TestLogExportObserver(t *testing.T) {
	var buf bytes.Buffer
	observer := LogExportObserver(slog.New(slog.NewTextHandler(&buf, nil)))
	status := 403
	observer("csv", Filter{Reason: "forbidden", Status: &status, MaxRecords: 10}, 2, nil)
	if !strings.Contains(buf.String(), "security events exported") ||
		!strings.Contains(buf.String(), "format=csv") ||
		!strings.Contains(buf.String(), "rows=2") {
		t.Fatalf("log = %s", buf.String())
	}
	buf.Reset()
	observer("ndjson", Filter{}, 0, errors.New("boom"))
	if !strings.Contains(buf.String(), "security events export failed") ||
		!strings.Contains(buf.String(), "err=boom") {
		t.Fatalf("failure log = %s", buf.String())
	}
}

func TestMultiExportObserver(t *testing.T) {
	var calls []string
	observer := MultiExportObserver(
		func(string, Filter, int64, error) { calls = append(calls, "a") },
		nil,
		func(string, Filter, int64, error) { calls = append(calls, "b") },
	)
	observer("csv", Filter{}, 1, nil)
	if len(calls) != 2 || calls[0] != "a" || calls[1] != "b" {
		t.Fatalf("calls = %+v", calls)
	}
}

func TestExportObserverPanicIsolation(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "events.db")), &gorm.Config{})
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
	if err := store.Write(context.Background(), []middleware.SecurityEvent{{Time: time.Now().UTC(), Reason: "forbidden", Status: 403}}); err != nil {
		t.Fatal(err)
	}
	store.SetExportObserver(func(string, Filter, int64, error) { panic("observer boom") })
	var buf bytes.Buffer
	if _, err := store.ExportNDJSON(context.Background(), Filter{}, &buf, 10); err != nil {
		t.Fatalf("export should not fail from observer panic: %v", err)
	}
	var calls atomic.Int32
	observer := MultiExportObserver(
		func(string, Filter, int64, error) { panic("boom") },
		func(string, Filter, int64, error) { calls.Add(1) },
	)
	observer("csv", Filter{}, 1, nil)
	if calls.Load() != 1 {
		t.Fatalf("second observer calls = %d", calls.Load())
	}
}

func TestExportObserverTimeout(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "events.db")), &gorm.Config{})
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
	if err := store.Write(context.Background(), []middleware.SecurityEvent{{Time: time.Now().UTC(), Reason: "forbidden", Status: 403}}); err != nil {
		t.Fatal(err)
	}
	registry := metrics.New("test")
	store.WithMetrics(registry)
	store.SetExportObserverTimeout(20 * time.Millisecond)
	store.SetExportObserver(func(string, Filter, int64, error) {
		time.Sleep(200 * time.Millisecond)
	})
	var buf bytes.Buffer
	started := time.Now()
	if _, err := store.ExportNDJSON(context.Background(), Filter{}, &buf, 10); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(started); elapsed > 150*time.Millisecond {
		t.Fatalf("export blocked for %v", elapsed)
	}
	rec := httptest.NewRecorder()
	registry.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if !strings.Contains(rec.Body.String(), "test_security_export_observer_timeouts_total 1") {
		t.Fatalf("timeout metric missing:\n%s", rec.Body.String())
	}
}
