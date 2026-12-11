package mq

import "testing"

func TestKafkaLag(t *testing.T) {
	if got := kafkaLag(10, 3, 0); got != 7 {
		t.Fatalf("lag = %d", got)
	}
	if got := kafkaLag(10, -1, 2); got != 8 {
		t.Fatalf("uncommitted lag = %d", got)
	}
	if got := kafkaLag(10, 10, 0); got != 0 {
		t.Fatalf("caught-up lag = %d", got)
	}
	if got := kafkaLag(-1, 0, 0); got != 0 {
		t.Fatalf("unknown latest lag = %d", got)
	}
	if got := kafkaLag(3, 5, 0); got != 0 {
		t.Fatalf("negative lag = %d", got)
	}
}

func TestKafkaBacklogValidation(t *testing.T) {
	var bus *KafkaBus
	if _, err := bus.Backlog(t.Context(), "topic", "group"); err == nil {
		t.Fatal("nil bus should fail")
	}
	bus, err := NewKafkaBus([]string{"127.0.0.1:1"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bus.Backlog(t.Context(), "", "group"); err == nil {
		t.Fatal("empty topic should fail")
	}
}
