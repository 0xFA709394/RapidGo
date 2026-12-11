package uploads

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"
)

// Janitor 定期清理过期上传会话与临时分片，实现 rapidgo.Component。
type Janitor struct {
	manager  *Manager
	interval time.Duration
	log      *slog.Logger

	mu      sync.Mutex
	started bool
	stop    chan struct{}
	done    chan struct{}
}

// NewJanitor 创建清理组件；interval<=0 默认 1h。
func NewJanitor(manager *Manager, interval time.Duration, log *slog.Logger) (*Janitor, error) {
	if manager == nil {
		return nil, fmt.Errorf("uploads: manager required")
	}
	if _, ok := manager.sessions.(SessionLister); !ok {
		return nil, fmt.Errorf("uploads: session store does not support listing")
	}
	if interval <= 0 {
		interval = time.Hour
	}
	if log == nil {
		log = slog.Default()
	}
	return &Janitor{manager: manager, interval: interval, log: log}, nil
}

// Name 组件名。
func (j *Janitor) Name() string { return "uploads-janitor" }

// Start 启动后台清理循环。
func (j *Janitor) Start(ctx context.Context) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.started {
		return fmt.Errorf("uploads: janitor already started")
	}
	stop := make(chan struct{})
	done := make(chan struct{})
	j.stop = stop
	j.done = done
	j.started = true
	go j.loop(stop, done)
	return nil
}

// Stop 停止清理循环；重复调用返回 nil。
func (j *Janitor) Stop(ctx context.Context) error {
	j.mu.Lock()
	if !j.started {
		j.mu.Unlock()
		return nil
	}
	stop, done := j.stop, j.done
	j.started = false
	j.mu.Unlock()
	close(stop)
	if ctx == nil {
		<-done
		return nil
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (j *Janitor) loop(stop, done chan struct{}) {
	defer close(done)
	ticker := time.NewTicker(j.interval)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			cleaned, err := j.manager.Cleanup(context.Background())
			j.manager.metrics.RecordUploadCleanup(err, cleaned)
			if err != nil {
				j.log.Warn("upload cleanup failed", "err", err)
			} else if cleaned > 0 {
				j.log.Info("expired uploads cleaned", "count", cleaned)
			}
		}
	}
}
