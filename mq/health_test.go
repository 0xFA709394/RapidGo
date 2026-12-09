package mq_test

import (
	"context"
	"testing"

	"github.com/rapidgo/rapidgo/mq"
)

func TestMemoryBusHealthCheck(t *testing.T) {
	bus := mq.NewMemoryBus(nil)
	component := mq.NewBusComponent(bus)
	if err := component.HealthCheck(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := bus.Close(); err != nil {
		t.Fatal(err)
	}
	if err := component.HealthCheck(context.Background()); err == nil {
		t.Fatal("expected closed memory bus error")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := bus.HealthCheck(ctx); err == nil {
		t.Fatal("expected canceled health check error")
	}
}

func TestKafkaHealthCheckFailure(t *testing.T) {
	bus, err := mq.NewKafkaBus([]string{"127.0.0.1:1"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := bus.HealthCheck(context.Background()); err == nil {
		t.Fatal("expected unavailable Kafka error")
	}
}
