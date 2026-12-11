// Package cache 封装 Redis 客户端，提供常用 KV/JSON 操作助手，
// 实现 rapidgo.Component。未启用 Redis 时业务不应注册该组件。
package cache

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"time"

	"github.com/rapidgo/rapidgo/redisx"

	"github.com/rapidgo/rapidgo/config"
	"github.com/rapidgo/rapidgo/internal/tlsutil"
	"github.com/rapidgo/rapidgo/logx"
	"github.com/rapidgo/rapidgo/metrics"
)

// ErrNotFound 缓存未命中。
var ErrNotFound = errors.New("cache: not found")

// Client Redis 缓存组件。
type Client struct {
	rdb   *redisx.Client
	log   *slog.Logger
	loads clientLoads

	metrics          *metrics.Metrics
	statsStop        chan struct{}
	statsWG          sync.WaitGroup
	lastWaitCount    int64
	lastWaitDuration time.Duration
}

// Open 创建 Redis 客户端。
func Open(cfg config.Redis, log *slog.Logger) (*Client, error) {
	if !cfg.Enabled {
		return nil, fmt.Errorf("cache: redis disabled in config")
	}
	if log == nil {
		log = slog.Default()
	}
	tlsConfig, err := redisTLSConfig(cfg.TLS)
	if err != nil {
		return nil, err
	}
	return &Client{
		rdb: redisx.NewClient(redisx.Options{
			Driver:              cfg.Driver,
			Addr:                cfg.Addr,
			Password:            cfg.Password,
			DB:                  cfg.DB,
			PoolSize:            cfg.PoolSize,
			DialTimeout:         cfg.DialTimeout,
			ReadTimeout:         cfg.ReadTimeout,
			WriteTimeout:        cfg.WriteTimeout,
			IdleCheckInterval:   cfg.IdleCheckInterval,
			TLSConfig:           tlsConfig,
			SlowQueryThreshold:  cfg.SlowQueryThreshold,
			SlowLogMaxPerSecond: cfg.SlowLogMaxPerSecond,
			SlowLog: func(command string, duration time.Duration) {
				log.Warn("slow redis command", "command", command, "duration", duration)
			},
		}),
		log: logx.Component(log, "cache"),
	}, nil
}

// Raw 返回底层 go-redis 客户端，便于使用完整 API。
func (c *Client) Raw() *redisx.Client { return c.rdb }

func redisTLSConfig(cfg config.RedisTLS) (*tls.Config, error) {
	if !cfg.Enabled {
		return nil, nil
	}
	minVersion := uint16(tls.VersionTLS12)
	if cfg.MinVersion == "1.3" {
		minVersion = tls.VersionTLS13
	}
	tlsConfig := &tls.Config{
		MinVersion:         minVersion,
		ServerName:         cfg.ServerName,
		InsecureSkipVerify: cfg.InsecureSkipVerify,
	}
	if cfg.CAFile != "" {
		data, err := os.ReadFile(cfg.CAFile)
		if err != nil {
			return nil, fmt.Errorf("cache: read redis CA: %w", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(data) {
			return nil, fmt.Errorf("cache: redis CA %s contains no certificate", cfg.CAFile)
		}
		tlsConfig.RootCAs = pool
	}
	if cfg.CertFile != "" {
		reloader, err := tlsutil.New(cfg.CertFile, cfg.KeyFile, minVersion)
		if err != nil {
			return nil, fmt.Errorf("cache: load redis client certificate: %w", err)
		}
		tlsConfig = reloader.TLSConfig()
		tlsConfig.ServerName = cfg.ServerName
		tlsConfig.InsecureSkipVerify = cfg.InsecureSkipVerify
		if cfg.CAFile != "" {
			data, err := os.ReadFile(cfg.CAFile)
			if err != nil {
				return nil, fmt.Errorf("cache: read redis CA: %w", err)
			}
			pool := x509.NewCertPool()
			if !pool.AppendCertsFromPEM(data) {
				return nil, fmt.Errorf("cache: redis CA %s contains no certificate", cfg.CAFile)
			}
			tlsConfig.RootCAs = pool
		}
	}
	return tlsConfig, nil
}

// WithMetrics 绑定 Redis 连接池指标。
func (c *Client) WithMetrics(m *metrics.Metrics) *Client {
	c.metrics = m
	c.rdb.WithMetrics(m)
	return c
}

// Name 组件名。
func (c *Client) Name() string { return "cache" }

// Start 连接探活。
func (c *Client) Start(ctx context.Context) error {
	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := c.rdb.Ping(pingCtx).Err(); err != nil {
		return fmt.Errorf("cache: ping %s: %w", c.rdb.Addr(), err)
	}
	if c.metrics != nil && c.statsStop == nil {
		stop := make(chan struct{})
		c.statsStop = stop
		c.statsWG.Add(1)
		go c.collectStats(stop)
	}
	c.log.Info("ready")
	return nil
}

func (c *Client) collectStats(stop <-chan struct{}) {
	defer c.statsWG.Done()
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	c.recordStats()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			c.recordStats()
		}
	}
}

func (c *Client) recordStats() {
	stats := c.rdb.PoolStats()
	waitCount := stats.WaitCount - c.lastWaitCount
	waitDuration := stats.WaitDuration - c.lastWaitDuration
	if waitCount < 0 {
		waitCount = 0
	}
	if waitDuration < 0 {
		waitDuration = 0
	}
	c.lastWaitCount = stats.WaitCount
	c.lastWaitDuration = stats.WaitDuration
	c.metrics.RecordRedisPool(stats.Open, stats.Idle, stats.InUse, waitCount, waitDuration)
}

// Stop 关闭连接。
func (c *Client) Stop(ctx context.Context) error {
	if stop := c.statsStop; stop != nil {
		close(stop)
		c.statsStop = nil
		c.statsWG.Wait()
	}
	return c.rdb.Close()
}

// Get 读取字符串值；未命中返回 ErrNotFound。
func (c *Client) Get(ctx context.Context, key string) (string, error) {
	v, err := c.rdb.Get(ctx, key).Result()
	if errors.Is(err, redisx.Nil) {
		c.metrics.RecordCacheMiss()
		return "", ErrNotFound
	}
	if err == nil {
		c.metrics.RecordCacheHit()
	}
	return v, err
}

// Set 写入字符串值，ttl<=0 表示不过期。
func (c *Client) Set(ctx context.Context, key, value string, ttl time.Duration) error {
	return c.rdb.Set(ctx, key, value, ttl).Err()
}

// Del 删除键。
func (c *Client) Del(ctx context.Context, keys ...string) error {
	return c.rdb.Del(ctx, keys...).Err()
}

// Incr 原子自增并返回结果。
func (c *Client) Incr(ctx context.Context, key string) (int64, error) {
	return c.rdb.Incr(ctx, key).Result()
}

// Expire 设置过期时间。
func (c *Client) Expire(ctx context.Context, key string, ttl time.Duration) error {
	return c.rdb.Expire(ctx, key, ttl).Err()
}

// JSONSet 序列化对象后写入。
func (c *Client) JSONSet(ctx context.Context, key string, v any, ttl time.Duration) error {
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("cache: marshal: %w", err)
	}
	return c.Set(ctx, key, string(data), ttl)
}

// JSONGet 读取并反序列化对象；未命中返回 ErrNotFound。
func (c *Client) JSONGet(ctx context.Context, key string, v any) error {
	s, err := c.Get(ctx, key)
	if err != nil {
		return err
	}
	if err := json.Unmarshal([]byte(s), v); err != nil {
		return fmt.Errorf("cache: unmarshal %s: %w", key, err)
	}
	return nil
}
