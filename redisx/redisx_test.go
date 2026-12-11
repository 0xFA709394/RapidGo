package redisx

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
)

func testClient(t *testing.T) (*Client, *miniredis.Miniredis) {
	t.Helper()
	mr := miniredis.RunT(t)
	client := NewClient(Options{Addr: mr.Addr(), PoolSize: 2})
	t.Cleanup(func() { _ = client.Close() })
	return client, mr
}

func TestBasicCommands(t *testing.T) {
	client, mr := testClient(t)
	ctx := context.Background()
	if err := client.Ping(ctx).Err(); err != nil {
		t.Fatal(err)
	}
	if err := client.Set(ctx, "k", "v", time.Minute).Err(); err != nil {
		t.Fatal(err)
	}
	value, err := client.Get(ctx, "k").Result()
	if err != nil || value != "v" {
		t.Fatalf("get = %q %v", value, err)
	}
	if _, err := client.Get(ctx, "missing").Result(); !errors.Is(err, Nil) {
		t.Fatalf("missing = %v", err)
	}
	if err := client.Set(ctx, "n", "1", 0).Err(); err != nil {
		t.Fatal(err)
	}
	n, err := client.Incr(ctx, "n").Result()
	if err != nil || n != 2 {
		t.Fatalf("incr = %d %v", n, err)
	}
	if count, err := client.Exists(ctx, "k", "missing").Result(); err != nil || count != 1 {
		t.Fatalf("exists = %v %v", count, err)
	}
	if set, err := client.SetNX(ctx, "k", "new", 0).Result(); err != nil || set {
		t.Fatalf("setnx existing = %v %v", set, err)
	}
	if set, err := client.SetNX(ctx, "new", "new", time.Minute).Result(); err != nil || !set {
		t.Fatalf("setnx new = %v %v", set, err)
	}
	deleted, err := client.Del(ctx, "k", "new").Result()
	if err != nil || deleted != 2 {
		t.Fatalf("del = %d %v", deleted, err)
	}
	// GETDEL
	_ = client.Set(ctx, "gd", "x", 0).Err()
	if text, err := client.GetDel(ctx, "gd").Result(); err != nil || text != "x" {
		t.Fatalf("getdel = %q %v", text, err)
	}
	if mr.Exists("gd") {
		t.Fatal("getdel did not delete")
	}
	// EVAL
	if err := client.Set(ctx, "counter", "1", 0).Err(); err != nil {
		t.Fatal(err)
	}
	result, err := client.Eval(ctx, `return redis.call('INCR', KEYS[1])`, []string{"counter"}).Int64()
	if err != nil || result != 2 {
		t.Fatalf("eval = %d %v", result, err)
	}
	// SCAN
	for i := 0; i < 5; i++ {
		_ = client.Set(ctx, "scan:"+string(rune('a'+i)), "1", 0).Err()
	}
	keys, _, err := client.Scan(ctx, 0, "scan:*", 10).Result()
	if err != nil || len(keys) != 5 {
		t.Fatalf("scan = %v %v", keys, err)
	}
}

func TestContextAndClose(t *testing.T) {
	client, _ := testClient(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := client.Ping(ctx).Err(); err == nil {
		t.Fatal("canceled context should fail")
	}
	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
	var nilClient *Client
	if err := nilClient.Ping(context.Background()).Err(); err == nil {
		t.Fatal("nil client should fail")
	}
}
