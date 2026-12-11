package cache_test

import (
	"context"
	"testing"
	"time"

	miniredis "github.com/alicebob/miniredis/v2"

	"github.com/rapidgo/rapidgo/cache"
	"github.com/rapidgo/rapidgo/config"
	"github.com/rapidgo/rapidgo/logx"
	"github.com/rapidgo/rapidgo/redisx"
)

func newTestCache(t *testing.T) *cache.Client {
	t.Helper()
	mr := miniredis.RunT(t)
	c, err := cache.Open(config.Redis{Enabled: true, Addr: mr.Addr()}, logx.New(logx.Options{Level: "error"}))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := c.Start(ctx); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { _ = c.Stop(ctx) })
	return c
}

func TestStringOps(t *testing.T) {
	c := newTestCache(t)
	ctx := context.Background()

	if _, err := c.Get(ctx, "missing"); err != cache.ErrNotFound {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	if err := c.Set(ctx, "k", "v", time.Minute); err != nil {
		t.Fatal(err)
	}
	v, err := c.Get(ctx, "k")
	if err != nil || v != "v" {
		t.Fatalf("get: %q %v", v, err)
	}
	n, err := c.Incr(ctx, "counter")
	if err != nil || n != 1 {
		t.Fatalf("incr: %d %v", n, err)
	}
	if err := c.Del(ctx, "k"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Get(ctx, "k"); err != cache.ErrNotFound {
		t.Fatalf("expected ErrNotFound after del, got %v", err)
	}
}

func TestJSONOps(t *testing.T) {
	c := newTestCache(t)
	ctx := context.Background()

	type obj struct {
		A int    `json:"a"`
		B string `json:"b"`
	}
	in := obj{A: 1, B: "x"}
	if err := c.JSONSet(ctx, "obj", in, 0); err != nil {
		t.Fatal(err)
	}
	var out obj
	if err := c.JSONGet(ctx, "obj", &out); err != nil {
		t.Fatal(err)
	}
	if out != in {
		t.Fatalf("roundtrip: %+v", out)
	}
	if err := c.JSONGet(ctx, "missing", &out); err != cache.ErrNotFound {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestOpenGoRedisBackend(t *testing.T) {
	mr := miniredis.RunT(t)
	c, err := cache.Open(config.Redis{Enabled: true, Driver: "go-redis", Addr: mr.Addr()},
		logx.New(logx.Options{Level: "error"}))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := c.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer c.Stop(ctx)
	if c.Raw().Driver() != redisx.DriverGoRedis {
		t.Fatalf("driver = %q", c.Raw().Driver())
	}
	if err := c.Set(ctx, "k", "v", time.Minute); err != nil {
		t.Fatal(err)
	}
	if value, err := c.Get(ctx, "k"); err != nil || value != "v" {
		t.Fatalf("get = %q %v", value, err)
	}
}
