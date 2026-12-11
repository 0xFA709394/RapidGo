package mq

import (
	"context"
	"errors"
	"fmt"
	"time"

	kafka "github.com/segmentio/kafka-go"
)

// Backlog 返回 Kafka topic 的积压：有 group 时返回已提交 offset 之后的 lag，
// 否则返回 topic 全部消息数（各分区 last-first 之和）。
func (b *KafkaBus) Backlog(ctx context.Context, topic, group string) (int64, error) {
	if b == nil || b.transport == nil {
		return 0, errors.New("mq: kafka bus required")
	}
	if topic == "" {
		return 0, errors.New("mq: topic required")
	}
	client := &kafka.Client{Addr: kafka.TCP(b.brokers...), Timeout: 10 * time.Second, Transport: b.transport}
	metadata, err := client.Metadata(ctx, &kafka.MetadataRequest{Topics: []string{topic}})
	if err != nil {
		return 0, fmt.Errorf("mq: kafka metadata: %w", err)
	}
	var partitions []int
	for _, t := range metadata.Topics {
		if t.Name != topic {
			continue
		}
		if t.Error != nil {
			return 0, fmt.Errorf("mq: kafka topic %s: %w", topic, t.Error)
		}
		for _, p := range t.Partitions {
			partitions = append(partitions, p.ID)
		}
	}
	if len(partitions) == 0 {
		return 0, fmt.Errorf("mq: kafka topic %s has no partitions", topic)
	}
	requests := make([]kafka.OffsetRequest, 0, len(partitions)*2)
	for _, partition := range partitions {
		requests = append(requests, kafka.FirstOffsetOf(partition), kafka.LastOffsetOf(partition))
	}
	offsets, err := client.ListOffsets(ctx, &kafka.ListOffsetsRequest{
		Topics: map[string][]kafka.OffsetRequest{topic: requests},
	})
	if err != nil {
		return 0, fmt.Errorf("mq: kafka list offsets: %w", err)
	}
	first := map[int]int64{}
	last := map[int]int64{}
	for _, p := range offsets.Topics[topic] {
		if p.Error != nil {
			return 0, fmt.Errorf("mq: kafka partition %d offsets: %w", p.Partition, p.Error)
		}
		first[p.Partition] = p.FirstOffset
		last[p.Partition] = p.LastOffset
	}
	if group == "" {
		var total int64
		for _, partition := range partitions {
			total += kafkaLag(last[partition], first[partition], first[partition])
		}
		b.metrics.RecordMQKafkaBacklog(topic, "", total)
		return total, nil
	}
	committed, err := client.OffsetFetch(ctx, &kafka.OffsetFetchRequest{
		GroupID: group, Topics: map[string][]int{topic: partitions},
	})
	if err != nil {
		return 0, fmt.Errorf("mq: kafka offset fetch: %w", err)
	}
	if committed.Error != nil {
		return 0, fmt.Errorf("mq: kafka offset fetch: %w", committed.Error)
	}
	positions := map[int]int64{}
	for _, p := range committed.Topics[topic] {
		if p.Error != nil {
			return 0, fmt.Errorf("mq: kafka partition %d committed offset: %w", p.Partition, p.Error)
		}
		positions[p.Partition] = p.CommittedOffset
	}
	var lag int64
	for _, partition := range partitions {
		lag += kafkaLag(last[partition], positions[partition], first[partition])
	}
	b.metrics.RecordMQKafkaBacklog(topic, group, lag)
	return lag, nil
}

func kafkaBacklogExceeded(lag, max int64) bool {
	return max >= 0 && lag > max
}

func kafkaLag(latest, committed, earliest int64) int64 {
	if latest < 0 {
		return 0
	}
	if committed < 0 {
		committed = earliest
	}
	if committed < 0 {
		committed = 0
	}
	if latest <= committed {
		return 0
	}
	return latest - committed
}
