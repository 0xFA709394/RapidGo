package s3

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/storage"
)

const (
	testAccessKey = "AKIDEXAMPLE"
	testSecretKey = "wJalrXUtnFEMI/K7MDENG+bPxRfiCYEXAMPLEKEY"
)

func fixedNow() time.Time { return time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC) }

func vectorStore(t *testing.T) *Store {
	t.Helper()
	s, err := New(Config{
		Endpoint: "https://s3.amazonaws.com", Region: "us-east-1", Bucket: "examplebucket",
		AccessKey: testAccessKey, SecretKey: testSecretKey, PathStyle: true, Now: fixedNow,
	})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestSignatureVector(t *testing.T) {
	s := vectorStore(t)
	req, err := http.NewRequest(http.MethodPut, "https://s3.amazonaws.com/examplebucket/test.txt", strings.NewReader("hello"))
	if err != nil {
		t.Fatal(err)
	}
	s.sign(req, sha256Hex([]byte("hello")))
	want := "AWS4-HMAC-SHA256 Credential=AKIDEXAMPLE/20130524/us-east-1/s3/aws4_request, " +
		"SignedHeaders=host;x-amz-content-sha256;x-amz-date, Signature=51583df23c3069b7090816f3d5540d834e35c8ccd9674cab278d860e0680b7c1"
	if got := req.Header.Get("Authorization"); got != want {
		t.Fatalf("authorization = %q\nwant %q", got, want)
	}
	if got := req.Header.Get("x-amz-date"); got != "20130524T000000Z" {
		t.Fatalf("amz date = %q", got)
	}
	sum := sha256.Sum256([]byte("hello"))
	if got := req.Header.Get("x-amz-content-sha256"); got != hex.EncodeToString(sum[:]) {
		t.Fatalf("payload hash = %q", got)
	}
}

func TestPresignVector(t *testing.T) {
	s := vectorStore(t)
	got, err := s.PresignGet("test.txt", 15*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	want := "https://s3.amazonaws.com/examplebucket/test.txt?X-Amz-Algorithm=AWS4-HMAC-SHA256&" +
		"X-Amz-Credential=AKIDEXAMPLE%2F20130524%2Fus-east-1%2Fs3%2Faws4_request&" +
		"X-Amz-Date=20130524T000000Z&X-Amz-Expires=900&X-Amz-Signature=" +
		"d79973cccff00ae7925f7bb590eecc3a7f993ce566492e08d0f07ea22e566dd0&X-Amz-SignedHeaders=host"
	if got != want {
		t.Fatalf("presigned url = %q\nwant %q", got, want)
	}
}

func TestObjectURL(t *testing.T) {
	pathStore, _ := New(Config{
		Endpoint: "https://minio.example.com/base", Bucket: "bucket", AccessKey: "a", SecretKey: "b", PathStyle: true,
	})
	u, err := pathStore.objectURL("a b/中文.txt", nil)
	if err != nil {
		t.Fatal(err)
	}
	if u.Host != "minio.example.com" || u.EscapedPath() != "/base/bucket/a%20b/%E4%B8%AD%E6%96%87.txt" {
		t.Fatalf("path style url = %s (%s)", u.String(), u.EscapedPath())
	}

	virtual, _ := New(Config{
		Endpoint: "https://s3.us-east-1.amazonaws.com", Bucket: "my-bucket", AccessKey: "a", SecretKey: "b",
	})
	u, err = virtual.objectURL("dir/file.txt", nil)
	if err != nil {
		t.Fatal(err)
	}
	if u.Host != "my-bucket.s3.us-east-1.amazonaws.com" || u.EscapedPath() != "/dir/file.txt" {
		t.Fatalf("virtual url = %s", u.String())
	}
}

func TestKeyValidation(t *testing.T) {
	s := vectorStore(t)
	for _, key := range []string{"", "/a", "a//b", "a/../b", "a/./b", strings.Repeat("x", 1025), "a\x00b"} {
		if _, err := s.objectURL(key, nil); !errors.Is(err, storage.ErrInvalidKey) {
			t.Fatalf("key %q error = %v", key, err)
		}
	}
}

type fakeS3 struct {
	mu      sync.Mutex
	objects map[string][]byte
	puts    atomic.Int32
	failPut int32
}

func newFakeS3(t *testing.T) (*fakeS3, *httptest.Server) {
	t.Helper()
	f := &fakeS3{objects: map[string][]byte{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/bucket/"):
			n := f.puts.Add(1)
			if n <= f.failPut {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`<Error><Code>InternalError</Code><Message>try again</Message></Error>`))
				return
			}
			body, _ := io.ReadAll(r.Body)
			sum := sha256.Sum256(body)
			if got := r.Header.Get("x-amz-content-sha256"); got != hex.EncodeToString(sum[:]) {
				t.Errorf("payload hash = %q", got)
			}
			f.mu.Lock()
			f.objects[strings.TrimPrefix(r.URL.Path, "/bucket/")] = body
			f.mu.Unlock()
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodGet && r.URL.Query().Get("list-type") == "2":
			w.Header().Set("Content-Type", "application/xml")
			_, _ = w.Write([]byte(`<ListBucketResult><Contents><Key>a.txt</Key><Size>1</Size><LastModified>2024-01-02T03:04:05Z</LastModified></Contents><Contents><Key>b.txt</Key><Size>2</Size><LastModified>2024-01-03T00:00:00Z</LastModified></Contents></ListBucketResult>`))
		case r.Method == http.MethodGet:
			key := strings.TrimPrefix(r.URL.Path, "/bucket/")
			f.mu.Lock()
			data, ok := f.objects[key]
			f.mu.Unlock()
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`<Error><Code>NoSuchKey</Code><Message>missing</Message><RequestId>r1</RequestId></Error>`))
				return
			}
			w.Header().Set("Content-Length", fmt.Sprint(len(data)))
			_, _ = w.Write(data)
		case r.Method == http.MethodDelete:
			key := strings.TrimPrefix(r.URL.Path, "/bucket/")
			f.mu.Lock()
			delete(f.objects, key)
			f.mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodHead:
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return f, srv
}

func fakeStore(t *testing.T, srv *httptest.Server) *Store {
	t.Helper()
	s, err := New(Config{
		Endpoint: srv.URL, Region: "us-east-1", Bucket: "bucket",
		AccessKey: "a", SecretKey: "b", PathStyle: true,
		MaxRetries: 2, RetryBackoff: time.Millisecond,
		PublicBaseURL: "https://cdn.example.com",
	})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestStoreOperations(t *testing.T) {
	f, srv := newFakeS3(t)
	s := fakeStore(t, srv)
	ctx := context.Background()

	obj, err := s.Put(ctx, "dir/中文.txt", strings.NewReader("hello"), 5)
	if err != nil {
		t.Fatal(err)
	}
	if obj.Key != "dir/中文.txt" || obj.Size != 5 {
		t.Fatalf("put object = %+v", obj)
	}

	body, got, err := s.Get(ctx, "dir/中文.txt")
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(body)
	_ = body.Close()
	if string(data) != "hello" || got.Size != 5 {
		t.Fatalf("get = %q %+v", data, got)
	}

	items, err := s.List(ctx, storage.ListOptions{Prefix: "dir/", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 || items[0].Key != "a.txt" || items[0].Size != 1 || items[0].ModTime.IsZero() {
		t.Fatalf("list = %+v", items)
	}

	public, err := s.PublicURL("dir/中文.txt")
	if err != nil {
		t.Fatal(err)
	}
	if public != "https://cdn.example.com/dir/%E4%B8%AD%E6%96%87.txt" {
		t.Fatalf("public url = %q", public)
	}
	if err := s.HealthCheck(ctx); err != nil {
		t.Fatal(err)
	}

	if err := s.Delete(ctx, "dir/中文.txt"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Get(ctx, "dir/中文.txt"); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("get deleted = %v", err)
	}
	if f.puts.Load() != 1 {
		t.Fatalf("puts = %d", f.puts.Load())
	}
}

func TestPutValidation(t *testing.T) {
	_, srv := newFakeS3(t)
	s := fakeStore(t, srv)
	ctx := context.Background()
	if _, err := s.Put(ctx, "k", nil, 0); err == nil {
		t.Fatal("nil content should fail")
	}
	if _, err := s.Put(ctx, "k", strings.NewReader("x"), -2); err == nil {
		t.Fatal("invalid size should fail")
	}
	if _, err := s.Put(ctx, "", strings.NewReader(""), 0); !errors.Is(err, storage.ErrInvalidKey) {
		t.Fatalf("invalid key = %v", err)
	}
	small, _ := New(Config{
		Endpoint: srv.URL, Bucket: "bucket", AccessKey: "a", SecretKey: "b", PathStyle: true, MaxPutBytes: 3,
	})
	if _, err := small.Put(ctx, "k", strings.NewReader("hello"), -1); !errors.Is(err, storage.ErrTooLarge) {
		t.Fatalf("too large = %v", err)
	}
	larger, _ := New(Config{
		Endpoint: srv.URL, Bucket: "bucket", AccessKey: "a", SecretKey: "b", PathStyle: true, MaxPutBytes: 10,
	})
	if _, err := larger.Put(ctx, "k", strings.NewReader("hi"), 5); !errors.Is(err, storage.ErrSizeMismatch) {
		t.Fatalf("size mismatch = %v", err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := small.Put(canceled, "k", strings.NewReader("hi"), 2); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled = %v", err)
	}
}

func TestS3Errors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`<Error><Code>AccessDenied</Code><Message>denied</Message><RequestId>req-9</RequestId></Error>`))
	}))
	defer srv.Close()
	s := fakeStore(t, srv)
	_, _, err := s.Get(context.Background(), "k")
	var pe *Error
	if !errors.As(err, &pe) || pe.Status != http.StatusForbidden || pe.Code != "AccessDenied" || pe.RequestID != "req-9" {
		t.Fatalf("error = %#v", err)
	}
	if _, err := s.Put(context.Background(), "k", strings.NewReader(""), 0); !errors.As(err, &pe) {
		t.Fatalf("put error = %v", err)
	}
	if err := s.HealthCheck(context.Background()); err == nil {
		t.Fatal("health check should fail")
	}
}

func TestRetry(t *testing.T) {
	f, srv := newFakeS3(t)
	f.failPut = 2
	s := fakeStore(t, srv)
	if _, err := s.Put(context.Background(), "k", strings.NewReader("data"), 4); err != nil {
		t.Fatal(err)
	}
	if f.puts.Load() != 3 {
		t.Fatalf("attempts = %d", f.puts.Load())
	}
}

func TestDeleteMissingIsNil(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()
	s := fakeStore(t, srv)
	if err := s.Delete(context.Background(), "missing"); err != nil {
		t.Fatalf("delete missing = %v", err)
	}
}

func TestSessionTokenAndPresign(t *testing.T) {
	s, err := New(Config{
		Endpoint: "https://s3.amazonaws.com", Bucket: "b", AccessKey: "a", SecretKey: "s",
		SessionToken: "token", PathStyle: true, Now: fixedNow,
	})
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest(http.MethodGet, "https://s3.amazonaws.com/b/k", nil)
	s.sign(req, emptyPayloadHash)
	if req.Header.Get("x-amz-security-token") != "token" {
		t.Fatal("missing session token header")
	}
	if !strings.Contains(req.Header.Get("Authorization"), "x-amz-security-token") {
		t.Fatalf("token not signed: %s", req.Header.Get("Authorization"))
	}
	presigned, err := s.PresignGet("k", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(presigned)
	if u.Query().Get("X-Amz-Security-Token") != "token" || u.Query().Get("X-Amz-Signature") == "" {
		t.Fatalf("presigned = %s", presigned)
	}
}

func TestConfigValidation(t *testing.T) {
	base := Config{Endpoint: "https://s3.amazonaws.com", Bucket: "b", AccessKey: "a", SecretKey: "s"}
	cases := []func(*Config){
		func(c *Config) { c.Endpoint = "" },
		func(c *Config) { c.Endpoint = "ftp://x" },
		func(c *Config) { c.Bucket = "a/b" },
		func(c *Config) { c.AccessKey = "" },
		func(c *Config) { c.SecretKey = "" },
		func(c *Config) { c.MaxPutBytes = -1 },
		func(c *Config) { c.MaxRetries = -1 },
		func(c *Config) { c.PresignTTL = 8 * 24 * time.Hour },
		func(c *Config) { c.PublicBaseURL = "bad" },
	}
	for i, mutate := range cases {
		cfg := base
		mutate(&cfg)
		if _, err := New(cfg); err == nil {
			t.Fatalf("case %d should fail", i)
		}
	}
	if _, err := New(base); err != nil {
		t.Fatal(err)
	}
}

func TestPublicURLUnsupported(t *testing.T) {
	s := vectorStore(t)
	if _, err := s.PublicURL("k"); !errors.Is(err, storage.ErrPublicURLUnsupported) {
		t.Fatalf("public url = %v", err)
	}
}

func TestPresignTTL(t *testing.T) {
	s := vectorStore(t)
	if _, err := s.PresignGet("k", -time.Second); err == nil {
		t.Fatal("negative ttl should fail")
	}
	if _, err := s.PresignGet("k", 8*24*time.Hour); err == nil {
		t.Fatal("long ttl should fail")
	}
}

var _ = bytes.NewReader
