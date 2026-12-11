# 内置 Redis 客户端（redisx）

`redisx` 是框架自带的轻量 RESP2 Redis 客户端，目标是逐步替换 `go-redis`。
当前已覆盖：

- 连接池、密码、DB 选择、Dial/Read/Write 超时
- `PING`、`GET`、`SET`、`SETNX`、`DEL`、`INCR`、`EXPIRE`、`EXISTS`
- `GETDEL`、`EVAL`、`SCAN`
- `StringCmd/StatusCmd/IntCmd/BoolCmd/Cmd/ScanCmd` 链式结果
- `redisx.Nil` 未命中哨兵

```go
client := redisx.NewClient(redisx.Options{
    Addr:     "127.0.0.1:6379",
    Password: os.Getenv("REDIS_PASSWORD"),
    DB:       0,
    PoolSize: 10,
})
defer client.Close()

if err := client.Set(ctx, "key", "value", time.Minute).Err(); err != nil { ... }
value, err := client.Get(ctx, "key").Result()
```

## 已迁移模块

- `quota`：`quota.NewRedisStore(redisxClient)`
- `signature`：`signature.NewRedisNonceStore(redisxClient, prefix)`

```go
client := redisx.NewClient(redisx.Options{Addr: os.Getenv("REDIS_ADDR")})
store, err := quota.NewRedisStore(client)
nonceStore := signature.NewRedisNonceStore(client, "sig:nonce:")
```

这些构造函数已改为接受 `*redisx.Client`，不再接受 go-redis 客户端。

## 尚未迁移

`auth`、`cache`、`mq`、`uploads`、`captcha`、`oauth2`、`idempotency`、`featureflag`、`im`
仍使用 go-redis 的高级命令（ZSet、Pipeline/WATCH、Streams、SCAN 迭代器等），后续按模块迁移。

## 边界

- 仅实现 RESP2，无 Redis Cluster/Sentinel/Redis 7 PubSub sharding；
- 当前命令面按框架使用逐步扩展，不是完整 Redis 客户端；
- 连接池为固定容量 channel，无空闲健康检查/自动剔除；
- TLS 尚未接入；
- 生产使用前应对目标命令与故障恢复做压测。
