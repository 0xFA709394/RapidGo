package s3

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestMultipartUpload(t *testing.T) {
	var mu sync.Mutex
	var completed []byte
	var aborted bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		_, create := query["uploads"]
		switch {
		case create && r.Method == http.MethodPost:
			_, _ = w.Write([]byte(`<InitiateMultipartUploadResult><UploadId>u1</UploadId></InitiateMultipartUploadResult>`))
		case r.Method == http.MethodPut && query.Get("partNumber") != "":
			_, _ = io.ReadAll(r.Body)
			w.Header().Set("ETag", `"etag-`+query.Get("partNumber")+`"`)
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodGet && query.Get("uploadId") != "":
			_, _ = w.Write([]byte(`<ListPartsResult><Part><PartNumber>1</PartNumber><ETag>"etag-1"</ETag><Size>3</Size><LastModified>2024-01-02T03:04:05Z</LastModified></Part></ListPartsResult>`))
		case r.Method == http.MethodPost && query.Get("uploadId") != "":
			mu.Lock()
			completed, _ = io.ReadAll(r.Body)
			mu.Unlock()
			_, _ = w.Write([]byte(`<CompleteMultipartUploadResult><Key>dir/file.bin</Key><ETag>"final"</ETag></CompleteMultipartUploadResult>`))
		case r.Method == http.MethodDelete:
			aborted = true
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer srv.Close()
	store := fakeStore(t, srv)
	ctx := context.Background()
	upload, err := store.CreateMultipartUpload(ctx, "dir/file.bin", "application/octet-stream")
	if err != nil || upload.UploadID != "u1" {
		t.Fatalf("create = %+v, %v", upload, err)
	}
	part, err := store.UploadPartBytes(ctx, upload.Key, upload.UploadID, 1, []byte("abc"))
	if err != nil || part.ETag != `"etag-1"` || part.Size != 3 {
		t.Fatalf("part = %+v, %v", part, err)
	}
	parts, err := store.ListParts(ctx, upload.Key, upload.UploadID)
	if err != nil || len(parts) != 1 || parts[0].Number != 1 || parts[0].Size != 3 {
		t.Fatalf("list = %+v, %v", parts, err)
	}
	object, err := store.CompleteMultipartUpload(ctx, upload.Key, upload.UploadID, []CompletedPart{
		{Number: 1, ETag: part.ETag, Size: 3},
	})
	if err != nil || object.Key != "dir/file.bin" || object.Size != 3 {
		t.Fatalf("complete = %+v, %v", object, err)
	}
	mu.Lock()
	body := string(completed)
	mu.Unlock()
	if !strings.Contains(body, "<PartNumber>1</PartNumber>") || !strings.Contains(body, "<ETag>&#34;etag-1&#34;</ETag>") {
		t.Fatalf("complete body = %s", body)
	}
	if err := store.AbortMultipartUpload(ctx, upload.Key, upload.UploadID); err != nil || !aborted {
		t.Fatalf("abort = %v aborted=%v", err, aborted)
	}
	presigned, err := store.PresignUploadPart(upload.Key, upload.UploadID, 2, 0)
	if err != nil {
		t.Fatal(err)
	}
	parsed, _ := url.Parse(presigned)
	if parsed.Query().Get("partNumber") != "2" || parsed.Query().Get("uploadId") != "u1" ||
		parsed.Query().Get("X-Amz-Signature") == "" {
		t.Fatalf("presigned = %s", presigned)
	}
}

func TestMultipartValidation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()
	store := fakeStore(t, srv)
	ctx := context.Background()
	if _, err := store.UploadPartBytes(ctx, "k", "u", 0, []byte("x")); err == nil {
		t.Fatal("part 0 should fail")
	}
	if _, err := store.UploadPart(ctx, "k", "u", 1, nil, 1); err == nil {
		t.Fatal("nil content should fail")
	}
	if _, err := store.UploadPartBytes(ctx, "k", "u", 1, nil); err == nil {
		t.Fatal("zero size should fail")
	}
	if _, err := store.CompleteMultipartUpload(ctx, "k", "u", nil); err == nil {
		t.Fatal("empty parts should fail")
	}
	if _, err := store.CompleteMultipartUpload(ctx, "k", "u", []CompletedPart{{Number: 1}}); err == nil {
		t.Fatal("missing etag should fail")
	}
	if _, err := store.ListParts(ctx, "k", ""); err == nil {
		t.Fatal("empty upload id should fail")
	}
	if _, err := store.PresignUploadPart("k", "u", 1, 8*24*time.Hour); err == nil {
		t.Fatal("ttl too long should fail")
	}
	if err := store.AbortMultipartUpload(ctx, "k", ""); err == nil {
		t.Fatal("empty abort id should fail")
	}
}
