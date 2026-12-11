# 内置 Redis 客户端（redisx）

`redisx` 是框架自带的 RESP2 Redis 客户端，默认使用；可通过配置切回 `go-redis` 兼容模式。
支持：

- 连接池、密码、DB 选择、Dial/Read/Write 超时
- `PING`、`GET`、`SET`、`SETNX`、`DEL`、`INCR`、`EXPIRE`、`EXISTS`
- `GETDEL`、`EVAL`、`SCAN`、`PTTL`
- ZSet：`ZADD`、`ZREM`、`ZREMRANGEBYSCORE`、`ZRANGEBYSCORE ... WITHSCORES`
- 事务：`WATCH`、`MULTI/EXEC`、`Tx.Pipelined`、普通 `Pipeline`
- Streams：`XADD`、`XGROUP CREATE ... MKSTREAM`、`XREAD`、`XREADGROUP`、`XAUTOCLAIM`、`XACK`
- `StringCmd/StatusCmd/IntCmd/BoolCmd/Cmd/ScanCmd/ZSliceCmd/XStreamSliceCmd/XAutoClaimCmd`
- `redisx.Nil` 未命中哨兵、`TxFailedErr` 事务冲突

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
- `captcha`：`captcha.NewRedisStore(redisxClient, prefix)`
- `oauth2`：`oauth2.NewRedisStateStore(redisxClient, prefix)`
- `idempotency`：`idempotency.NewRedisStore(redisxClient)`
- `featureflag`：`featureflag.NewRedisSource(manager, redisxClient, key, interval)`
- `im`：`im.NewRedisPresence(redisxClient)`
- `uploads`：`uploads.NewRedisSessionStore(redisxClient, prefix)`
- `httpx/middleware`：`middleware.RedisRateLimit(redisxClient, opts)`
- `cache`：`cache.Open` 内部使用 `redisx`，`cache.Client.Raw()` 返回 `*redisx.Client`

```go
client := redisx.NewClient(redisx.Options{Addr: os.Getenv("REDIS_ADDR")})
store, err := quota.NewRedisStore(client)
nonceStore := signature.NewRedisNonceStore(client, "sig:nonce:")
```

这些构造函数统一接受 `*redisx.Client`；驱动由 `redisx.Options.Driver`/`redis.driver` 选择。

## 驱动开关

配置 `redis.driver`：

```yaml
redis:
  enabled: true
  driver: redisx        # 默认；框架内置 RESP2 实现
  addr: "127.0.0.1:6379"
  password: ""
  db: 0
  pool_size: 10
  dial_timeout: 5s
  read_timeout: 5s
  write_timeout: 5s
  idle_check_interval: 30s
```

也可在代码中选择：

```go
client := redisx.NewClient(redisx.Options{
    Driver: redisx.DriverGoRedis, // 或 redisx.DriverNative
    Addr:   os.Getenv("REDIS_ADDR"),
})
```

- `redisx`：默认，连接池 + 内置 RESP2，支持 ZSet、事务、Streams；
- `go-redis`：走 `github.com/redis/go-redis/v9`，用于兼容旧部署、Cluster/Sentinel 等
  官方客户端高级能力；框架通过 `Do` 复用相同命令面，强制 RESP2 以确保返回结构与内置实现一致；
- 非法 `redis.driver` 会在配置校验阶段报错；
- 两套驱动共用 `*redisx.Client` 公共 API，业务模块无需改代码。

`cache.Open` 会读取 `config.Redis.Driver`；`auth`/`mq` 等接收 `*redisx.Client` 的构造器
按传入客户端实际使用的驱动运行。

## 慢命令日志

```yaml
redis:
  slow_query_threshold: 100ms # 0=关闭
  slow_log_max_per_second: 10  # 每秒最多日志条数；0=不限制
```

`cache` 会在命令耗时超过阈值时输出 WARN：

```text
level=WARN msg="slow redis command" command="GET" duration=250ms
```

底层也可直接设置：

```go
redisx.NewClient(redisx.Options{
    Addr:               addr,
    SlowQueryThreshold: 100 * time.Millisecond,
    SlowLog: func(command string, duration time.Duration) { ... },
})
```

- 只记录命令名与耗时，不记录 key/value，避免敏感信息泄漏；
- 慢命令阈值以下不记录；
- 回调在命令完成后同步执行，应快速返回。

## 连接池指标

```go
redisClient.WithMetrics(metrics.New(cfg.App.Name))
```

`Start` 后每 15 秒采集：

```text
app_redis_pool_open_connections 2
app_redis_pool_idle_connections 1
app_redis_pool_in_use_connections 1
app_redis_pool_wait_count_total 0
app_redis_pool_wait_duration_seconds_total 0
app_redis_commands_total{command="GET",result="ok"} 42
app_redis_commands_total{command="GET",result="error"} 1
app_redis_command_duration_seconds_count{command="GET"} 43
app_redis_slow_logs_dropped_total 5
app_cache_hits_total 1000
app_cache_misses_total 20
```

内置 redisx 与 go-redis 驱动均支持；`wait` 指标为增量累计。`Stop` 停止采集。

## TLS

```yaml
redis:
  tls:
    enabled: true
    ca_file: "/etc/redis/ca.pem"
    cert_file: "/etc/redis/client.pem"
    key_file: "/etc/redis/client-key.pem"
    server_name: "redis.internal"
    min_version: "1.2" # 默认
```

- 支持服务端 TLS、可选客户端证书（mTLS）；
- `ca_file` 为空时使用系统根证书；
- `cert_file` 与 `key_file` 必须同时配置；
- 客户端证书支持热更新（文件 mtime 变化后新连接加载），CA 文件变更仍需重启；
- `min_version` 仅 1.2/1.3；
- 内置 `redisx` 与 `go-redis` 驱动均使用该配置；
- `insecure_skip_verify` 仅用于测试，生产禁止。

## 完整迁移

`auth` 与 `mq` 已完成迁移，默认使用内置 `redisx`；`go-redis` 仅作为可选驱动保留。

## 边界

- 仅实现 RESP2，无 Redis Cluster/Sentinel/Redis 7 PubSub sharding；
- 当前命令面按框架使用逐步扩展，不是完整 Redis 客户端；
- 连接池为固定容量 channel，`pool_size` 同时限制活跃连接总数与空闲连接数；
- 无空闲连接健康检查/自动剔除；命令失败会关闭该连接，下次重新拨号；
- TLS 尚未接入；
- 生产使用前应对目标命令与故障恢复做压测。
