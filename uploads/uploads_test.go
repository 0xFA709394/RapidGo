package uploads

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/httpx"
	"github.com/rapidgo/rapidgo/storage"
)

func httpxRouter() *httpx.Router { return httpx.NewRouter() }

func setup(t *testing.T, opts Options) (*Manager, *MemorySessionStore, *storage.Local) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "objects")
	store, err := storage.NewLocal(storage.LocalOptions{Root: root, MaxBytes: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	sessions := NewMemorySessionStore()
	opts.Store = store
	opts.Sessions = sessions
	if opts.TempDir == "" {
		opts.TempDir = filepath.Join(t.TempDir(), "chunks")
	}
	manager, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	return manager, sessions, store
}

func TestChunkedUploadFlow(t *testing.T) {
	manager, sessions, store := setup(t, Options{ChunkSize: 4})
	ctx := context.Background()
	view, err := manager.Create(ctx, CreateRequest{Size: 10, Filename: "a.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if view.TotalChunks != 3 || view.NextChunk != 0 || len(view.Received) != 0 {
		t.Fatalf("view = %+v", view)
	}
	if _, err := manager.UploadChunk(ctx, view.ID, 0, strings.NewReader("abcd")); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.UploadChunk(ctx, view.ID, 2, strings.NewReader("ij")); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.UploadChunk(ctx, view.ID, 0, strings.NewReader("abcd")); err != nil {
		t.Fatalf("duplicate chunk: %v", err)
	}
	status, err := manager.Status(ctx, view.ID)
	if err != nil {
		t.Fatal(err)
	}
	if status.NextChunk != 1 || len(status.Received) != 2 {
		t.Fatalf("status = %+v", status)
	}
	if _, err := manager.Complete(ctx, view.ID); !errors.Is(err, ErrIncomplete) {
		t.Fatalf("incomplete = %v", err)
	}
	if _, err := manager.UploadChunk(ctx, view.ID, 1, strings.NewReader("efgh")); err != nil {
		t.Fatal(err)
	}
	object, err := manager.Complete(ctx, view.ID)
	if err != nil {
		t.Fatal(err)
	}
	if object.Size != 10 {
		t.Fatalf("object = %+v", object)
	}
	body, got, err := store.Get(ctx, object.Key)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(body)
	_ = body.Close()
	if string(data) != "abcdefghij" || got.Size != 10 {
		t.Fatalf("content = %q %+v", data, got)
	}
	if _, err := manager.Status(ctx, view.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("status after complete = %v", err)
	}
	if sessions.Len() != 0 {
		t.Fatalf("sessions = %d", sessions.Len())
	}
	if _, err := os.Stat(manager.sessionDir(view.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("session dir still exists: %v", err)
	}
}

func TestChunkValidationAndAbort(t *testing.T) {
	manager, sessions, _ := setup(t, Options{ChunkSize: 4})
	ctx := context.Background()
	view, err := manager.Create(ctx, CreateRequest{Size: 10})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.UploadChunk(ctx, view.ID, 1, strings.NewReader("abc")); !errors.Is(err, ErrChunkSize) {
		t.Fatalf("short chunk = %v", err)
	}
	if _, err := manager.UploadChunk(ctx, view.ID, 1, strings.NewReader("abcde")); !errors.Is(err, ErrChunkSize) {
		t.Fatalf("long chunk = %v", err)
	}
	if _, err := manager.UploadChunk(ctx, view.ID, 3, strings.NewReader("ab")); !errors.Is(err, ErrInvalidChunk) {
		t.Fatalf("bad index = %v", err)
	}
	if _, err := manager.UploadChunk(ctx, "../bad", 0, strings.NewReader("abcd")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("bad id = %v", err)
	}
	if err := manager.Abort(ctx, view.ID); err != nil {
		t.Fatal(err)
	}
	if sessions.Len() != 0 {
		t.Fatalf("sessions = %d", sessions.Len())
	}
	if _, err := manager.Status(ctx, view.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("status = %v", err)
	}
	if _, err := os.Stat(manager.sessionDir(view.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("session dir exists: %v", err)
	}
}

func TestChecksumMismatch(t *testing.T) {
	manager, sessions, store := setup(t, Options{ChunkSize: 4})
	ctx := context.Background()
	view, err := manager.Create(ctx, CreateRequest{Size: 4, SHA256: strings.Repeat("0", 64)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.UploadChunk(ctx, view.ID, 0, strings.NewReader("abcd")); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Complete(ctx, view.ID); !errors.Is(err, ErrChecksum) {
		t.Fatalf("checksum = %v", err)
	}
	if _, _, err := store.Get(ctx, view.Key); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("object should be deleted: %v", err)
	}
	// 失败后会话与分片保留，可重试或 abort。
	if _, err := manager.Status(ctx, view.ID); err != nil {
		t.Fatalf("status after checksum failure = %v", err)
	}
	if sessions.Len() != 1 {
		t.Fatalf("sessions = %d", sessions.Len())
	}
}

func TestExpiry(t *testing.T) {
	manager, sessions, _ := setup(t, Options{ChunkSize: 4, TTL: 10 * time.Millisecond})
	view, err := manager.Create(context.Background(), CreateRequest{Size: 4})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	if _, err := manager.Status(context.Background(), view.ID); !errors.Is(err, ErrExpired) {
		t.Fatalf("expiry = %v", err)
	}
	if sessions.Len() != 0 {
		t.Fatalf("sessions = %d", sessions.Len())
	}
	if _, err := os.Stat(manager.sessionDir(view.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("session dir exists: %v", err)
	}
}

func TestCreateValidation(t *testing.T) {
	manager, _, _ := setup(t, Options{MaxSize: 10, ChunkSize: 4, MaxChunks: 3})
	ctx := context.Background()
	for _, req := range []CreateRequest{
		{Size: 0},
		{Size: 11},
		{Size: 10, ChunkSize: 1},
		{Size: 10, SHA256: "abc"},
		{Size: 10, Filename: "bad\r\n.txt"},
		{Size: 10, Key: "/absolute"},
		{Size: 10, Key: "a/../b"},
	} {
		if _, err := manager.Create(ctx, req); err == nil {
			t.Fatalf("request %+v should fail", req)
		}
	}
	// 10/4 向上取整 3 个分片，刚好允许。
	if _, err := manager.Create(ctx, CreateRequest{Size: 10, Key: "uploads/a"}); err != nil {
		t.Fatal(err)
	}
}

func TestConcurrentChunks(t *testing.T) {
	manager, _, _ := setup(t, Options{ChunkSize: 100})
	ctx := context.Background()
	view, err := manager.Create(ctx, CreateRequest{Size: 200})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for index, data := range map[int]string{0: strings.Repeat("a", 100), 1: strings.Repeat("b", 100)} {
		wg.Add(1)
		go func(index int, data string) {
			defer wg.Done()
			if _, err := manager.UploadChunk(ctx, view.ID, index, strings.NewReader(data)); err != nil {
				t.Errorf("chunk %d: %v", index, err)
			}
		}(index, data)
	}
	wg.Wait()
	if _, err := manager.Complete(ctx, view.ID); err != nil {
		t.Fatal(err)
	}
}

func TestHTTPEndpoints(t *testing.T) {
	manager, _, _ := setup(t, Options{ChunkSize: 4})
	router := httpxRouter()
	if err := manager.Register(router, "/api/uploads"); err != nil {
		t.Fatal(err)
	}
	if err := manager.Register(router, "/api/uploads"); err == nil {
		t.Fatal("duplicate register should fail")
	}

	create := httptest.NewRequest(http.MethodPost, "/api/uploads", strings.NewReader(`{"size":10,"chunk_size":4,"filename":"a.txt"}`))
	create.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, create)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status = %d body=%s", rec.Code, rec.Body.String())
	}
	var env struct {
		Data View `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil || env.Data.ID == "" {
		t.Fatalf("create = %s, %v", rec.Body.String(), err)
	}
	id := env.Data.ID
	upload := func(index int, data string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPut, "/api/uploads/"+id+"/chunks/"+strconv.Itoa(index), strings.NewReader(data))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	for index, data := range []string{"abcd", "efgh", "ij"} {
		if rec := upload(index, data); rec.Code != http.StatusOK {
			t.Fatalf("chunk %d status=%d body=%s", index, rec.Code, rec.Body.String())
		}
	}
	complete := httptest.NewRequest(http.MethodPost, "/api/uploads/"+id+"/complete", nil)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, complete)
	if rec.Code != http.StatusOK {
		t.Fatalf("complete status=%d body=%s", rec.Code, rec.Body.String())
	}
	status := httptest.NewRequest(http.MethodGet, "/api/uploads/"+id, nil)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, status)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status after complete = %d", rec.Code)
	}
}

func TestHTTPIncompleteAndAbort(t *testing.T) {
	manager, _, _ := setup(t, Options{ChunkSize: 4})
	router := httpxRouter()
	if err := manager.Register(router, "/uploads"); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/uploads", strings.NewReader(`{"size":8}`)))
	if rec.Code != http.StatusCreated {
		t.Fatalf("create = %d", rec.Code)
	}
	var env struct {
		Data View `json:"data"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &env)
	complete := httptest.NewRequest(http.MethodPost, "/uploads/"+env.Data.ID+"/complete", nil)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, complete)
	if rec.Code != http.StatusConflict {
		t.Fatalf("incomplete = %d body=%s", rec.Code, rec.Body.String())
	}
	abort := httptest.NewRequest(http.MethodDelete, "/uploads/"+env.Data.ID, nil)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, abort)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("abort = %d", rec.Code)
	}
}

func TestManagerValidation(t *testing.T) {
	if _, err := New(Options{}); err == nil {
		t.Fatal("nil store should fail")
	}
	store, _ := storage.NewLocal(storage.LocalOptions{Root: t.TempDir()})
	if _, err := New(Options{Store: store, ChunkSize: 10, MaxChunkSize: 5}); err == nil {
		t.Fatal("chunk > max should fail")
	}
	manager, _, _ := setup(t, Options{ChunkSize: 4})
	if err := manager.Register(nil, "/uploads"); err == nil {
		t.Fatal("nil router should fail")
	}
	if err := manager.Register(httpxRouter(), ""); err != nil {
		// empty prefix defaults to /uploads
		if err != nil {
			t.Fatal(err)
		}
	}
}

type scanFunc func(context.Context, io.Reader) error

func (f scanFunc) Scan(ctx context.Context, r io.Reader) error { return f(ctx, r) }

func TestCompleteScannerRejects(t *testing.T) {
	manager, _, store := setup(t, Options{
		ChunkSize: 4,
		Scanner: scanFunc(func(_ context.Context, r io.Reader) error {
			data, err := io.ReadAll(r)
			if err != nil {
				return err
			}
			if strings.Contains(string(data), "evil") {
				return errors.New("malware detected")
			}
			return nil
		}),
	})
	ctx := context.Background()
	view, err := manager.Create(ctx, CreateRequest{Size: 4, Filename: "a.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.UploadChunk(ctx, view.ID, 0, strings.NewReader("evil")); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Complete(ctx, view.ID); !errors.Is(err, ErrScanFailed) {
		t.Fatalf("complete error = %v", err)
	}
	if _, _, err := store.Get(ctx, view.Key); err == nil {
		t.Fatal("rejected content must not be stored")
	}
}

func TestCompleteScannerAcceptsAndRewinds(t *testing.T) {
	manager, _, store := setup(t, Options{
		ChunkSize: 4,
		Scanner: scanFunc(func(_ context.Context, r io.Reader) error {
			_, err := io.Copy(io.Discard, r)
			return err
		}),
	})
	ctx := context.Background()
	view, err := manager.Create(ctx, CreateRequest{Size: 4, Filename: "a.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.UploadChunk(ctx, view.ID, 0, strings.NewReader("data")); err != nil {
		t.Fatal(err)
	}
	object, err := manager.Complete(ctx, view.ID)
	if err != nil {
		t.Fatal(err)
	}
	reader, _, err := store.Get(ctx, object.Key)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	data, err := io.ReadAll(reader)
	if err != nil || string(data) != "data" {
		t.Fatalf("stored = %q %v", data, err)
	}
}

func TestCompleteAllowedTypes(t *testing.T) {
	manager, _, _ := setup(t, Options{ChunkSize: 4, AllowedTypes: []string{"text/plain"}})
	ctx := context.Background()
	view, err := manager.Create(ctx, CreateRequest{Size: 4})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.UploadChunk(ctx, view.ID, 0, strings.NewReader("data")); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Complete(ctx, view.ID); err != nil {
		t.Fatal(err)
	}

	rejecting, _, rejectingStore := setup(t, Options{ChunkSize: 4, AllowedTypes: []string{"image/*"}})
	view, err = rejecting.Create(ctx, CreateRequest{Size: 4})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rejecting.UploadChunk(ctx, view.ID, 0, strings.NewReader("data")); err != nil {
		t.Fatal(err)
	}
	if _, err := rejecting.Complete(ctx, view.ID); !errors.Is(err, ErrUnsupportedType) {
		t.Fatalf("complete error = %v", err)
	}
	if _, _, err := rejectingStore.Get(ctx, view.Key); err == nil {
		t.Fatal("rejected content must not be stored")
	}
}

func TestCreateAllowedExtensions(t *testing.T) {
	manager, _, _ := setup(t, Options{ChunkSize: 4, AllowedExts: []string{"txt", ".PNG"}})
	ctx := context.Background()
	if _, err := manager.Create(ctx, CreateRequest{Size: 4, Filename: "a.txt"}); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Create(ctx, CreateRequest{Size: 4, Filename: "b.PNG"}); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Create(ctx, CreateRequest{Size: 4, Filename: "evil.exe"}); !errors.Is(err, ErrUnsupportedExt) {
		t.Fatalf("exe error = %v", err)
	}
	if _, err := manager.Create(ctx, CreateRequest{Size: 4}); !errors.Is(err, ErrUnsupportedExt) {
		t.Fatalf("missing filename error = %v", err)
	}
}
