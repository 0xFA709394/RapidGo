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
		return checker.HealthCheck(ctx)
	}
	return nil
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
