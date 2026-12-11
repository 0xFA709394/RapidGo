package mq

import (
	"context"
	"errors"
	"fmt"
	"time"

	kafka "github.com/segmentio/kafka-go"
)

type healthChecker interface {
	HealthCheck(ctx context.Context) error
}

// HealthCheck 将底层 Bus 探活接入 health.Checker；不支持探活的 Bus 返回 nil。
func (c *BusComponent) HealthCheck(ctx context.Context) error {
	if checker, ok := c.bus.(healthChecker); ok {
		if err := checker.HealthCheck(ctx); err != nil {
			return err
		}
	}
	for _, check := range c.checks {
		checker, ok := c.bus.(backlogChecker)
		if !ok {
			return errors.New("mq: bus does not support backlog checks")
		}
		lag, err := checker.Backlog(ctx, check.topic, check.group)
		if err != nil {
			return fmt.Errorf("mq: backlog %s: %w", check.topic, err)
		}
		c.metrics.RecordMQBacklog(check.topic, check.group, lag)
		if lag > check.max {
			return fmt.Errorf("mq: backlog %d exceeds limit %d for %s", lag, check.max, check.topic)
		}
	}
	return nil
}

// Backlog 返回 topic 当前进程内订阅队列总深度；group 参数忽略。
func (b *MemoryBus) Backlog(ctx context.Context, topic, group string) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	var depth int64
	for _, sub := range b.subs[topic] {
		depth += int64(len(sub.ch))
	}
	return depth, nil
}

// HealthCheck 检查 memory Bus 是否已关闭。
func (b *MemoryBus) HealthCheck(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return errors.New("mq: memory bus closed")
	}
	return nil
}

// HealthCheck 通过 Kafka Metadata 验证至少一个 broker 可正常响应。
func (b *KafkaBus) HealthCheck(ctx context.Context) error {
	if len(b.brokers) == 0 {
		return errors.New("mq: kafka brokers required")
	}
	checkCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	client := &kafka.Client{Addr: kafka.TCP(b.brokers...), Timeout: 3 * time.Second, Transport: b.transport}
	if _, err := client.Metadata(checkCtx, &kafka.MetadataRequest{}); err != nil {
		return fmt.Errorf("mq: kafka metadata: %w", err)
	}
	if limit := b.backlogLimit; limit != nil {
		lag, err := b.Backlog(checkCtx, limit.Topic, limit.Group)
		if err != nil {
			return fmt.Errorf("mq: kafka backlog: %w", err)
		}
		if kafkaBacklogExceeded(lag, limit.Max) {
			return fmt.Errorf("mq: kafka backlog %d exceeds limit %d for %s/%s", lag, limit.Max, limit.Topic, limit.Group)
		}
	}
	return nil
}
