package redisx

import (
	"context"
	"errors"
	"net"
	"sync"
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

func TestGoRedisDriver(t *testing.T) {
	mr := miniredis.RunT(t)
	client := NewClient(Options{Addr: mr.Addr(), Driver: DriverGoRedis, PoolSize: 2})
	t.Cleanup(func() { _ = client.Close() })
	if client.Driver() != DriverGoRedis {
		t.Fatalf("driver = %s", client.Driver())
	}
	ctx := context.Background()
	if err := client.Ping(ctx).Err(); err != nil {
		t.Fatal(err)
	}
	if err := client.Set(ctx, "k", "v", time.Minute).Err(); err != nil {
		t.Fatal(err)
	}
	if value, err := client.Get(ctx, "k").Result(); err != nil || value != "v" {
		t.Fatalf("get = %q %v", value, err)
	}
	if _, err := client.Get(ctx, "missing").Result(); !errors.Is(err, Nil) {
		t.Fatalf("missing = %v", err)
	}
	if set, err := client.SetNX(ctx, "nx", "1", time.Minute).Result(); err != nil || !set {
		t.Fatalf("setnx = %v %v", set, err)
	}
	if _, err := client.Eval(ctx, `return redis.call('INCR', KEYS[1])`, []string{"k"}).Int64(); err == nil {
		// k 不是数字，应返回 Redis 错误；这里验证错误能透传。
		t.Fatal("expected eval type error")
	}
	if _, err := client.ZAdd(ctx, "z", Z{Score: 1, Member: "a"}, Z{Score: 2, Member: "b"}).Result(); err != nil {
		t.Fatal(err)
	}
	items, err := client.ZRangeByScoreWithScores(ctx, "z", &ZRangeBy{Min: "-inf", Max: "+inf"}).Result()
	if err != nil || len(items) != 2 || items[1].Member != "b" {
		t.Fatalf("zrange = %+v %v", items, err)
	}
}

func TestGoRedisDriverTransactionAndStreams(t *testing.T) {
	mr := miniredis.RunT(t)
	client := NewClient(Options{Addr: mr.Addr(), Driver: DriverGoRedis})
	t.Cleanup(func() { _ = client.Close() })
	ctx := context.Background()
	if err := client.Watch(ctx, func(tx *Tx) error {
		_, err := tx.Pipelined(ctx, func(pipe *Pipeline) error {
			pipe.Set(ctx, "tx", "1", time.Minute)
			return nil
		})
		return err
	}, "tx"); err != nil {
		t.Fatal(err)
	}
	if value, err := client.Get(ctx, "tx").Result(); err != nil || value != "1" {
		t.Fatalf("tx get = %q %v", value, err)
	}
	id, err := client.XAdd(ctx, &XAddArgs{Stream: "s", Values: map[string]any{"value": "hello"}}).Result()
	if err != nil || id == "" {
		t.Fatalf("xadd = %q %v", id, err)
	}
	if err := client.XGroupCreateMkStream(ctx, "s", "g", "0").Err(); err != nil {
		t.Fatal(err)
	}
	streams, err := client.XReadGroup(ctx, &XReadGroupArgs{Group: "g", Consumer: "c", Streams: []string{"s", ">"}, Count: 10}).Result()
	if err != nil || len(streams) != 1 || len(streams[0].Messages) != 1 {
		t.Fatalf("xreadgroup = %+v %v", streams, err)
	}
	if err := client.XAck(ctx, "s", "g", streams[0].Messages[0].ID).Err(); err != nil {
		t.Fatal(err)
	}
}

func TestConnectionPoolCapsActiveConnections(t *testing.T) {
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer lis.Close()
	var mu sync.Mutex
	var accepted []net.Conn
	serverDone := make(chan struct{})
	go func() {
		defer close(serverDone)
		for {
			conn, err := lis.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			accepted = append(accepted, conn)
			mu.Unlock()
			// 不读取、不回复，让客户端命令阻塞。
		}
	}()
	t.Cleanup(func() {
		_ = lis.Close()
		mu.Lock()
		for _, conn := range accepted {
			_ = conn.Close()
		}
		mu.Unlock()
		<-serverDone
	})

	client := NewClient(Options{Addr: lis.Addr().String(), PoolSize: 1, ReadTimeout: 5 * time.Second})
	t.Cleanup(func() { _ = client.Close() })
	firstDone := make(chan error, 1)
	go func() {
		firstDone <- client.Get(context.Background(), "k").Err()
	}()
	time.Sleep(50 * time.Millisecond)

	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if err := client.Get(ctx, "k").Err(); err == nil {
		t.Fatal("second command should block on the capped pool")
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("second command was not blocked by pool cap: %s", elapsed)
	}
	client.Close()
	lis.Close()
	mu.Lock()
	for _, conn := range accepted {
		_ = conn.Close()
	}
	mu.Unlock()
	select {
	case <-firstDone:
	case <-time.After(time.Second):
		t.Fatal("first command did not return")
	}
}

func TestIdleConnectionRevalidation(t *testing.T) {
	first := miniredis.NewMiniRedis()
	if err := first.StartAddr("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	addr := first.Addr()
	client := NewClient(Options{Addr: addr, PoolSize: 1, IdleCheckInterval: 10 * time.Millisecond})
	t.Cleanup(func() { _ = client.Close() })
	ctx := context.Background()
	if err := client.Set(ctx, "k", "v", 0).Err(); err != nil {
		t.Fatal(err)
	}
	if value, err := client.Get(ctx, "k").Result(); err != nil || value != "v" {
		t.Fatalf("first get = %q %v", value, err)
	}
	first.Close()

	time.Sleep(20 * time.Millisecond)
	second := miniredis.NewMiniRedis()
	if err := second.StartAddr(addr); err != nil {
		t.Fatalf("restart miniredis: %v", err)
	}
	t.Cleanup(func() { second.Close() })
	if err := client.Set(ctx, "k", "v2", 0).Err(); err != nil {
		t.Fatalf("write after restart = %v", err)
	}
	if value, err := client.Get(ctx, "k").Result(); err != nil || value != "v2" {
		t.Fatalf("get after restart = %q %v", value, err)
	}
}
