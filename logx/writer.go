package logx

import (
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// rotatingWriter 是按大小轮转的日志 writer，替代 lumberjack。
type rotatingWriter struct {
	mu         sync.Mutex
	filename   string
	maxSize    int64
	maxBackups int
	maxAge     time.Duration
	compress   bool

	file *os.File
	size int64
}

func newRotatingWriter(filename string, maxSizeMB, maxBackups, maxAgeDays int, compress bool) (*rotatingWriter, error) {
	if strings.TrimSpace(filename) == "" {
		return nil, fmt.Errorf("logx: log filename required")
	}
	if maxSizeMB <= 0 {
		maxSizeMB = 100
	}
	if maxBackups <= 0 {
		maxBackups = 7
	}
	w := &rotatingWriter{
		filename: filename, maxSize: int64(maxSizeMB) << 20,
		maxBackups: maxBackups, compress: compress,
	}
	if maxAgeDays > 0 {
		w.maxAge = time.Duration(maxAgeDays) * 24 * time.Hour
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.openLocked(); err != nil {
		return nil, err
	}
	w.cleanupLocked()
	return w, nil
}

func (w *rotatingWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file == nil {
		if err := w.openLocked(); err != nil {
			return 0, err
		}
	}
	if w.size > 0 && w.size+int64(len(p)) > w.maxSize {
		if err := w.rotateLocked(); err != nil {
			return 0, err
		}
	}
	n, err := w.file.Write(p)
	w.size += int64(n)
	return n, err
}

func (w *rotatingWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file == nil {
		return nil
	}
	err := w.file.Close()
	w.file = nil
	return err
}

func (w *rotatingWriter) openLocked() error {
	if dir := filepath.Dir(w.filename); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("logx: create log dir: %w", err)
		}
	}
	file, err := os.OpenFile(w.filename, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("logx: open log file: %w", err)
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return fmt.Errorf("logx: stat log file: %w", err)
	}
	w.file = file
	w.size = info.Size()
	return nil
}

func (w *rotatingWriter) rotateLocked() error {
	if w.file != nil {
		_ = w.file.Close()
		w.file = nil
	}
	backup := fmt.Sprintf("%s.%s", w.filename, time.Now().Format("20060102-150405.000000000"))
	if err := os.Rename(w.filename, backup); err != nil && !os.IsNotExist(err) {
		// 重命名失败时尝试继续写入原文件，避免日志彻底丢失。
		_ = w.openLocked()
		return fmt.Errorf("logx: rotate log: %w", err)
	}
	if w.compress {
		if err := compressFile(backup); err != nil {
			_ = os.Remove(backup)
		}
	}
	w.cleanupLocked()
	return w.openLocked()
}

func (w *rotatingWriter) cleanupLocked() {
	matches, err := filepath.Glob(w.filename + ".*")
	if err != nil {
		return
	}
	type backup struct {
		path    string
		modTime time.Time
	}
	backups := make([]backup, 0, len(matches))
	for _, path := range matches {
		info, err := os.Stat(path)
		if err != nil || info.IsDir() {
			continue
		}
		backups = append(backups, backup{path: path, modTime: info.ModTime()})
	}
	sort.Slice(backups, func(i, j int) bool { return backups[i].modTime.After(backups[j].modTime) })
	now := time.Now()
	kept := 0
	for _, item := range backups {
		if w.maxAge > 0 && now.Sub(item.modTime) > w.maxAge {
			_ = os.Remove(item.path)
			continue
		}
		kept++
		if kept > w.maxBackups {
			_ = os.Remove(item.path)
		}
	}
}

func compressFile(path string) error {
	source, err := os.Open(path)
	if err != nil {
		return err
	}
	defer source.Close()
	target, err := os.Create(path + ".gz")
	if err != nil {
		return err
	}
	writer := gzip.NewWriter(target)
	if _, err := io.Copy(writer, source); err != nil {
		_ = writer.Close()
		_ = target.Close()
		_ = os.Remove(path + ".gz")
		return err
	}
	if err := writer.Close(); err != nil {
		_ = target.Close()
		_ = os.Remove(path + ".gz")
		return err
	}
	if err := target.Close(); err != nil {
		_ = os.Remove(path + ".gz")
		return err
	}
	return os.Remove(path)
}
