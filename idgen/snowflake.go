// Package idgen 提供分布式 ID 生成：Snowflake（有序 64 位数字）、
// ULID（有序 26 位字符串）与加密随机的短 ID。
package idgen

import (
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"
)

var (
	// ErrClockRollback 表示系统时钟回拨超过允许的容忍窗口。
	ErrClockRollback = errors.New("idgen: clock moved backwards")
	// ErrTimestampExhausted 表示 41 位毫秒时间戳已用尽。
	ErrTimestampExhausted = errors.New("idgen: snowflake timestamp exhausted")
)

const (
	snowflakeNodeBits = 10
	snowflakeSeqBits  = 12
	maxNodeID         = (1 << snowflakeNodeBits) - 1
	maxSequence       = (1 << snowflakeSeqBits) - 1
	timestampBits     = 41
)

var defaultEpoch = time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)

// SnowflakeOption 配置 Snowflake 生成器。
type SnowflakeOption func(*snowflakeConfig)

type snowflakeConfig struct {
	epoch     time.Time
	now       func() time.Time
	tolerance time.Duration
}

// WithEpoch 设置自定义起始时间（必须早于或等于当前时间）。
func WithEpoch(epoch time.Time) SnowflakeOption {
	return func(c *snowflakeConfig) { c.epoch = epoch }
}

// WithClock 设置时钟函数，主要用于测试。
func WithClock(now func() time.Time) SnowflakeOption {
	return func(c *snowflakeConfig) {
		if now != nil {
			c.now = now
		}
	}
}

// WithRollbackTolerance 设置允许的时钟回拨窗口，默认 5ms。
func WithRollbackTolerance(tolerance time.Duration) SnowflakeOption {
	return func(c *snowflakeConfig) { c.tolerance = tolerance }
}

// Snowflake 是并发安全的有序 ID 生成器。
type Snowflake struct {
	mu        sync.Mutex
	nodeID    int64
	epochMs   int64
	epoch     time.Time
	now       func() time.Time
	tolerance int64 // 毫秒
	lastMs    int64
	sequence  int64
	started   bool
}

// NewSnowflake 创建 Snowflake 生成器。nodeID 取值 0-1023。
func NewSnowflake(nodeID int64, opts ...SnowflakeOption) (*Snowflake, error) {
	if nodeID < 0 || nodeID > maxNodeID {
		return nil, fmt.Errorf("idgen: node id must be 0-%d", maxNodeID)
	}
	cfg := snowflakeConfig{epoch: defaultEpoch, now: time.Now, tolerance: 5 * time.Millisecond}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	if cfg.epoch.IsZero() {
		return nil, fmt.Errorf("idgen: epoch required")
	}
	if cfg.tolerance < 0 {
		return nil, fmt.Errorf("idgen: rollback tolerance must not be negative")
	}
	now := cfg.now()
	if now.Before(cfg.epoch) {
		return nil, fmt.Errorf("idgen: epoch %s is after current time", cfg.epoch.Format(time.RFC3339))
	}
	return &Snowflake{
		nodeID:    nodeID,
		epochMs:   cfg.epoch.UnixMilli(),
		epoch:     cfg.epoch,
		now:       cfg.now,
		tolerance: cfg.tolerance.Milliseconds(),
		lastMs:    -1,
	}, nil
}

// NodeID 返回节点编号。
func (s *Snowflake) NodeID() int64 { return s.nodeID }

// Epoch 返回起始时间。
func (s *Snowflake) Epoch() time.Time { return s.epoch }

// Next 生成下一个 64 位 ID。并发调用保证唯一且单调递增。
func (s *Snowflake) Next() (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for {
		now := s.now().UnixMilli()
		if now < s.lastMs {
			if s.lastMs-now > s.tolerance {
				return 0, ErrClockRollback
			}
			now = s.lastMs
		}
		if now == s.lastMs && s.started && s.sequence >= maxSequence {
			// 当前毫秒序列用尽，等待时钟前进；回拨超过容忍窗口则报错。
			time.Sleep(100 * time.Microsecond)
			continue
		}
		if now != s.lastMs {
			s.lastMs = now
			s.sequence = 0
		} else {
			s.sequence++
		}
		s.started = true
		elapsed := now - s.epochMs
		if elapsed < 0 || elapsed >= 1<<timestampBits {
			return 0, ErrTimestampExhausted
		}
		id := (elapsed << (snowflakeNodeBits + snowflakeSeqBits)) |
			(s.nodeID << snowflakeSeqBits) | s.sequence
		return id, nil
	}
}

// NextString 生成下一个 ID 的十进制字符串。
func (s *Snowflake) NextString() (string, error) {
	id, err := s.Next()
	if err != nil {
		return "", err
	}
	return strconv.FormatInt(id, 10), nil
}

// Parts 是 Snowflake ID 的拆解结果。
type Parts struct {
	ID        int64
	Timestamp time.Time
	NodeID    int64
	Sequence  int64
}

// Parse 拆解由同一 epoch 生成的 Snowflake ID。
func (s *Snowflake) Parse(id int64) (Parts, error) {
	if id <= 0 {
		return Parts{}, fmt.Errorf("idgen: invalid snowflake id %d", id)
	}
	sequence := id & maxSequence
	nodeID := (id >> snowflakeSeqBits) & maxNodeID
	elapsed := id >> (snowflakeSeqBits + snowflakeNodeBits)
	if elapsed < 0 {
		return Parts{}, fmt.Errorf("idgen: invalid snowflake id %d", id)
	}
	return Parts{
		ID:        id,
		Timestamp: time.UnixMilli(s.epochMs + elapsed).UTC(),
		NodeID:    nodeID,
		Sequence:  sequence,
	}, nil
}
