package mq

import (
	"context"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/config"
)

func TestConfigHelpers(t *testing.T) {
	cfg := config.MQ{
		ConsumerConcurrency: 4,
		RetryMaxAttempts:    3,
		RetryInitialBackoff: time.Second,
		RetryMaxBackoff:     5 * time.Second,
		DeadLetterTopic:     "dead",
	}
	opts := SubscribeOptionsFromConfig(cfg, "orders", "worker")
	if opts.Topic != "orders" || opts.Group != "worker" || opts.Concurrency != 4 {
		t.Fatalf("subscribe options = %+v", opts)
	}
	retry := RetryOptionsFromConfig(cfg, nil, nil)
	if retry.MaxAttempts != 3 || retry.InitialBackoff != time.Second || retry.MaxBackoff != 5*time.Second || retry.DeadLetterTopic != "dead" {
		t.Fatalf("retry options = %+v", retry)
	}
	consumer := NewConsumerWithConfig(NewMemoryBus(nil), cfg, "worker", "orders", func(context.Context, Message) error { return nil }, nil)
	if consumer.opts.Group != "worker" || consumer.opts.Concurrency != 4 {
		t.Fatalf("consumer opts = %+v", consumer.opts)
	}
}
