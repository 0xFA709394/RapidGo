package featureflag

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

// RedisSource 从 Redis key 轮询 JSON 特性开关（支持 {"flags":[...]} 或裸数组），
// 适合多实例共享开关配置。实现 rapidgo.Component。
type RedisSource struct {
	manager  *Manager
	rdb      redis.UniversalClient
	key      string
	interval time.Duration
	log      *slog.Logger

	mu       sync.Mutex
	started  bool
	stop     chan struct{}
	done     chan struct{}
	lastHash [32]byte
	hasLast  bool
}

// NewRedisSource 创建 Redis 特性开关源；interval<=0 使用 30s。
func NewRedisSource(manager *Manager, rdb redis.UniversalClient, key string, interval time.Duration) (*RedisSource, error) {
	if manager == nil {
		return nil, fmt.Errorf("featureflag: manager required")
	}
	if rdb == nil {
		return nil, fmt.Errorf("featureflag: redis client required")
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return nil, fmt.Errorf("featureflag: redis key required")
	}
	if interval <= 0 {
		interval = 30 * time.Second
	}
	return &RedisSource{
		manager: manager, rdb: rdb, key: key, interval: interval,
		log: slog.Default(),
	}, nil
}

// WithLogger 设置日志 logger。
func (s *RedisSource) WithLogger(log *slog.Logger) *RedisSource {
	if log != nil {
		s.log = log
	}
	return s
}

// Name 组件名。
func (s *RedisSource) Name() string { return "featureflag-redis" }

// Start 首次加载并启动轮询；Redis 缺失/非法时启动失败。
func (s *RedisSource) Start(ctx context.Context) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.started {
		return fmt.Errorf("featureflag: redis source already started")
	}
	if err := s.reloadLocked(ctx); err != nil {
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
func (s *RedisSource) Stop(ctx context.Context) error {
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

// Reload 立即从 Redis 拉取；内容未变化时跳过解析/替换。
func (s *RedisSource) Reload(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reloadLocked(ctx)
}

func (s *RedisSource) reloadLocked(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	data, err := s.rdb.Get(ctx, s.key).Bytes()
	if errors.Is(err, redis.Nil) {
		return fmt.Errorf("featureflag: redis key %q not found", s.key)
	}
	if err != nil {
		return fmt.Errorf("featureflag: read redis key: %w", err)
	}
	if len(data) > maxConfigBytes {
		return fmt.Errorf("featureflag: redis value exceeds %d bytes", maxConfigBytes)
	}
	hash := sha256.Sum256(data)
	if s.hasLast && hash == s.lastHash {
		return nil
	}
	if err := s.manager.LoadJSON(data); err != nil {
		return err
	}
	s.lastHash = hash
	s.hasLast = true
	s.log.Info("feature flags reloaded", "source", "redis", "key", s.key)
	return nil
}

func (s *RedisSource) loop(stop, done chan struct{}) {
	defer close(done)
	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			// 失败保留旧配置，下个周期继续重试。
			if err := s.Reload(context.Background()); err != nil {
				s.log.Warn("feature flag redis reload failed", "key", s.key, "err", err)
			}
		}
	}
}
