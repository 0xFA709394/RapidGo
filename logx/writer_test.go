package logx

import (
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestRotatingWriter(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	writer, err := newRotatingWriter(path, 1, 2, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	payload := strings.Repeat("x", 700*1024)
	for i := 0; i < 4; i++ {
		if _, err := writer.Write([]byte(payload)); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	matches, _ := filepath.Glob(path + ".*")
	if len(matches) == 0 || len(matches) > 2 {
		t.Fatalf("backups = %v", matches)
	}
	data, err := os.ReadFile(path)
	if err != nil || len(data) == 0 {
		t.Fatalf("current log = %d, %v", len(data), err)
	}
}

func TestRotatingWriterCompressAndConcurrency(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")
	writer, err := newRotatingWriter(path, 1, 3, 0, true)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				_, _ = writer.Write([]byte("concurrent log line\n"))
			}
		}()
	}
	wg.Wait()
	_, _ = writer.Write([]byte(strings.Repeat("y", 1100*1024)))
	_ = writer.Close()
	matches, _ := filepath.Glob(path + ".*.gz")
	if len(matches) == 0 {
		t.Fatalf("compressed backups missing: %v", matches)
	}
	file, err := os.Open(matches[0])
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	reader, err := gzip.NewReader(file)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	if _, err := io.ReadAll(reader); err != nil {
		t.Fatal(err)
	}
}

func TestLogxNewWritesFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "logs", "app.log")
	logger := New(Options{Output: path, Format: "json", Level: "info"})
	logger.Info("hello", "key", "value")
	// logger 的 writer 未 Close，数据已写入文件。
	data, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(data), "hello") {
		t.Fatalf("log = %q, %v", data, err)
	}
	if _, err := newRotatingWriter("", 1, 1, 0, false); err == nil {
		t.Fatal("empty filename should fail")
	}
}
