package featureflag

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"time"
)

// FileSource 把 YAML/JSON 开关文件加载到 Manager，并周期性检查文件变化实现热更新。
// 实现 rapidgo.Component 所需的 Name/Start/Stop，可直接注册到 App。
type FileSource struct {
	manager  *Manager
	path     string
	interval time.Duration
	log      *slog.Logger

	mu       sync.Mutex
	started  bool
	stop     chan struct{}
	done     chan struct{}
	lastMod  time.Time
	lastSize int64
}

// NewFileSource 创建文件热加载组件。interval<=0 使用 30 秒。
func NewFileSource(manager *Manager, path string, interval time.Duration) (*FileSource, error) {
	if manager == nil {
		return nil, fmt.Errorf("featureflag: manager required")
	}
	if path == "" {
		return nil, fmt.Errorf("featureflag: config path required")
	}
	if interval <= 0 {
		interval = 30 * time.Second
	}
	return &FileSource{
		manager:  manager,
		path:     path,
		interval: interval,
		log:      slog.Default(),
	}, nil
}

// WithLogger 设置热加载组件的 logger。
func (s *FileSource) WithLogger(log *slog.Logger) *FileSource {
	if log != nil {
		s.log = log
	}
	return s
}

// Name 组件名。
func (s *FileSource) Name() string { return "featureflag" }

// Start 首次加载文件并启动后台轮询；文件非法时启动失败。
func (s *FileSource) Start(ctx context.Context) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.started {
		return fmt.Errorf("featureflag: file source already started")
	}
	if err := s.loadLocked(); err != nil {
		return err
	}
	stop := make(chan struct{})
	done := make(chan struct{})
	s.stop = stop
	s.done = done
	s.started = true
	go s.loop(stop, done)
	return nil
}

// Stop 停止轮询；重复调用返回 nil。
func (s *FileSource) Stop(ctx context.Context) error {
	s.mu.Lock()
	if !s.started {
		s.mu.Unlock()
		return nil
	}
	stop, done := s.stop, s.done
	s.started = false
	s.mu.Unlock()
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

func (s *FileSource) loadLocked() error {
	info, err := os.Stat(s.path)
	if err != nil {
		return fmt.Errorf("featureflag: stat %s: %w", s.path, err)
	}
	if info.Size() > maxConfigBytes {
		return fmt.Errorf("featureflag: %s exceeds %d bytes", s.path, maxConfigBytes)
	}
	if err := s.manager.LoadFile(s.path); err != nil {
		return err
	}
	s.lastMod = info.ModTime()
	s.lastSize = info.Size()
	return nil
}

func (s *FileSource) loop(stop, done chan struct{}) {
	defer close(done)
	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			s.reloadIfChanged()
		}
	}
}

func (s *FileSource) reloadIfChanged() {
	info, err := os.Stat(s.path)
	if err != nil {
		s.log.Warn("feature flag reload skipped", "path", s.path, "err", err)
		return
	}
	s.mu.Lock()
	unchanged := info.ModTime().Equal(s.lastMod) && info.Size() == s.lastSize
	s.mu.Unlock()
	if unchanged {
		return
	}
	if info.Size() > maxConfigBytes {
		s.log.Warn("feature flag reload skipped: file too large", "path", s.path, "size", info.Size())
		return
	}
	// LoadFile 成功时才会原子替换；失败保留旧配置，下个周期继续重试。
	if err := s.manager.LoadFile(s.path); err != nil {
		s.log.Warn("feature flag reload failed", "path", s.path, "err", err)
		return
	}
	s.mu.Lock()
	s.lastMod = info.ModTime()
	s.lastSize = info.Size()
	s.mu.Unlock()
	s.log.Info("feature flags reloaded", "path", s.path)
}
