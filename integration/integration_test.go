//go:build integration

// 集成测试：需要真实基础设施（docker compose up -d），
// 通过环境变量门控，未设置时自动跳过。运行方式见 Makefile integration 目标。
package integration_test

import (
	"context"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/cache"
	"github.com/rapidgo/rapidgo/config"
	"github.com/rapidgo/rapidgo/logx"
	"github.com/rapidgo/rapidgo/mq"
	"github.com/rapidgo/rapidgo/orm"
)

// quietLog 静默日志（集成测试输出保持干净）。
func requireEnv(t *testing.T, key string) string {
	t.Helper()
	v := os.Getenv(key)
	if v == "" {
		t.Skipf("%s not set (docker compose up -d first)", key)
	}
	return v
}

func quietLog() *slog.Logger { return logx.New(logx.Options{Level: "error"}) }

func TestMySQLIntegration(t *testing.T) {
	dsn := requireEnv(t, "RAPIDGO_IT_MYSQL_DSN")
	db, err := orm.Open(config.DB{
		Enabled: true, Driver: "mysql", DSN: dsn,
		AutoMigrate: true, MaxOpenConns: 5,
	}, quietLog())
	if err != nil {
		t.Fatalf("open mysql: %v", err)
	}
	ctx := context.Background()
	type itRow struct {
		ID   uint   `gorm:"primaryKey"`
		Name string `gorm:"size:64"`
		orm.Timestamps
	}
	if err := db.AutoMigrate(&itRow{}).Start(ctx); err != nil {
		t.Fatalf("start/migrate: %v", err)
	}
	t.Cleanup(func() { _ = db.Stop(ctx) })

	repo := orm.NewRepo[itRow](db.DB)
	row := &itRow{Name: "mysql-it"}
	if err := repo.Create(ctx, row); err != nil {
		t.Fatalf("create: %v", err)
	}
	got, err := repo.GetByID(ctx, row.ID)
	if err != nil || got.Name != "mysql-it" {
		t.Fatalf("get: %+v %v", got, err)
	}
	if _, total, err := repo.List(ctx, 1, 10); err != nil || total < 1 {
		t.Fatalf("list: total=%d err=%v", total, err)
	}
}

func TestRedisIntegration(t *testing.T) {
	addr := requireEnv(t, "RAPIDGO_IT_REDIS_ADDR")
	c, err := cache.Open(config.Redis{Enabled: true, Addr: addr}, quietLog())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := c.Start(ctx); err != nil {
		t.Fatalf("ping: %v", err)
	}
	t.Cleanup(func() { _ = c.Stop(ctx) })

	if err := c.JSONSet(ctx, "it:key", map[string]int{"n": 1}, time.Minute); err != nil {
		t.Fatal(err)
	}
	var out map[string]int
	if err := c.JSONGet(ctx, "it:key", &out); err != nil || out["n"] != 1 {
		t.Fatalf("json roundtrip: %+v %v", out, err)
	}
	locker := &cache.RedisLocker{Client: c}
	release, ok, err := locker.Acquire(ctx, "it-lock", 5*time.Second)
	if err != nil || !ok {
		t.Fatalf("lock: ok=%v err=%v", ok, err)
	}
	release()
	if _, ok, _ := locker.Acquire(ctx, "it-lock", 5*time.Second); !ok {
		t.Fatal("reacquire after release should succeed")
	}
}

func TestKafkaIntegration(t *testing.T) {
	brokers := requireEnv(t, "RAPIDGO_IT_KAFKA_BROKERS")
	bus, err := mq.NewKafkaBus([]string{brokers}, quietLog())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bus.Close() })

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	received := make(chan string, 4)
	stop, err := bus.Subscribe(ctx, mq.SubscribeOptions{
		Topic: "rapidgo-it", Group: "it-group", Concurrency: 1,
	}, func(_ context.Context, m mq.Message) error {
		received <- string(m.Value)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)

	// 组内位移提交需要一点时间生效；重试发布直到收到或超时
	deadline := time.After(15 * time.Second)
	for {
		ctxP, cancelP := context.WithTimeout(context.Background(), 5*time.Second)
		err := bus.Publish(ctxP, mq.Message{Topic: "rapidgo-it", Key: []byte("k"), Value: []byte("hello-kafka")})
		cancelP()
		if err != nil {
			t.Fatalf("publish: %v", err)
		}
		select {
		case v := <-received:
			if v != "hello-kafka" {
				t.Fatalf("unexpected: %s", v)
			}
			return
		case <-time.After(2 * time.Second):
		}
		select {
		case <-deadline:
			t.Fatal("kafka message not received in time")
		default:
		}
	}
}
