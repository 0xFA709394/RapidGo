package httpx

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
)

func uploadContext(t *testing.T, filename string, content []byte) (*Ctx, string) {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", filename)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/upload", &body)
	request.Header.Set("Content-Type", writer.FormDataContentType())
	return newCtx(httptest.NewRecorder(), request), t.TempDir()
}

func TestSaveUploadWithOptionsValidatesContentAndExtension(t *testing.T) {
	png := append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte("image"), 100)...)
	ctx, dir := uploadContext(t, "avatar.PNG", png)
	result, err := ctx.SaveUploadWithOptions("file", dir, UploadOptions{
		AllowedTypes: []string{"image/png"}, AllowedExtensions: []string{".png"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.ContentType != "image/png" || result.Size != int64(len(png)) || result.SavedName == "" {
		t.Fatalf("upload result = %#v", result)
	}
	if _, err := os.Stat(dir + "/" + result.SavedName); err != nil {
		t.Fatal(err)
	}
}

func TestSaveUploadWithOptionsRejectsFakeTypeAndExtension(t *testing.T) {
	png := []byte("\x89PNG\r\n\x1a\nimage")
	ctx, dir := uploadContext(t, "fake.png", []byte("plain text"))
	if _, err := ctx.SaveUploadWithOptions("file", dir, UploadOptions{
		AllowedTypes: []string{"image/png"}, AllowedExtensions: []string{".png"},
	}); err == nil {
		t.Fatal("expected fake MIME rejection")
	}
	ctx, dir = uploadContext(t, "fake.jpg", png)
	if _, err := ctx.SaveUploadWithOptions("file", dir, UploadOptions{
		AllowedTypes: []string{"image/png"}, AllowedExtensions: []string{".png"},
	}); err == nil {
		t.Fatal("expected extension rejection")
	}
}

func TestSaveUploadWithOptionsRejectsActualOverflowAndCleansFile(t *testing.T) {
	ctx, dir := uploadContext(t, "large.txt", []byte("12345"))
	if _, err := ctx.SaveUploadWithOptions("file", dir, UploadOptions{MaxBytes: 4, AllowedTypes: []string{"text/plain"}}); err == nil {
		t.Fatal("expected actual size error")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("overflow files = %#v", entries)
	}
}
