package mq

import (
	"context"
	"testing"
)

func TestBusComponentBacklogCheck(t *testing.T) {
	bus := NewMemoryBus(nil)
	bus.mu.Lock()
	bus.subs["orders-dlq"] = []*memorySub{{topic: "orders-dlq", ch: make(chan Message, 2)}}
	bus.subs["orders-dlq"][0].ch <- Message{Topic: "orders-dlq"}
	bus.mu.Unlock()
	component := NewBusComponent(bus).WithBacklogCheck("orders-dlq", "", 0)
	if err := component.HealthCheck(context.Background()); err == nil {
		t.Fatal("expected backlog limit error")
	}
	component = NewBusComponent(bus).WithBacklogCheck("orders-dlq", "", 1)
	if err := component.HealthCheck(context.Background()); err != nil {
		t.Fatal(err)
	}
}
