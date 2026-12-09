# Redis 分布式限流

`middleware.RedisRateLimit` 使用 Redis Lua 原子执行 INCR、PEXPIRE 和 PTTL，在多实例
之间共享固定窗口额度。进程内 RateLimit 适合单机，多实例生产环境应使用共享实现。

## 按 IP 限流

```go
redisClient, _ := cache.Open(cfg.Redis, log)
api.POST("/login", handler.Login,
    middleware.RedisRateLimit(redisClient.Raw(), middleware.RedisRateLimitOptions{
        Limit:     5,
        Window:    time.Minute,
        KeyPrefix: "rapidgo:login-rate:",
        FailOpen:  false,
    }),
)
```

默认 Limit=60、Window=1 分钟、KeyFunc=RateLimitByIP。方法、路由模板和限流主体经过
SHA-256 后组成 Redis key，避免把原始用户标识放进 key。超限返回 HTTP 429 / 42900，
并带 Retry-After。

## 按用户或服务账号限流

```go
api.POST("/orders", handler.CreateOrder,
    middleware.JWT(cfg.JWT.Secret),
    middleware.RedisRateLimit(redisClient.Raw(), middleware.RedisRateLimitOptions{
        Limit:    100,
        Window:   time.Minute,
        KeyFunc:  middleware.RateLimitByUser,
        FailOpen: false,
    }),
)
```

RateLimitByUser 使用统一 Principal.UserID，匿名回退到 IP，应放在 JWT/API Key 后面。
也可以自定义 KeyFunc 返回租户 ID、API Key ID 或用户+租户组合。权限认证和限流顺序
应按业务决定：登录接口通常按 IP，已认证资源通常按用户或租户。

响应包含：

- `X-RateLimit-Limit`：窗口总额度。
- `X-RateLimit-Remaining`：剩余额度，最低为 0。
- `X-RateLimit-Reset`：预计重置 Unix 秒时间。
- `Retry-After`：仅超限时返回，向上取整秒数。

## Redis 故障策略

- `FailOpen=false`（默认）：Redis 故障返回 HTTP 503，不进入业务。登录、支付、短信
  验证码和安全敏感接口推荐 fail-closed。
- `FailOpen=true`：Redis 故障时跳过限流，优先可用性。普通读取接口可选择，但应配置
  Redis 告警，避免长期无保护运行。

固定窗口在窗口边界可能允许约两倍流量，例如第 59 秒 60 次、下一分钟开始又 60 次。
需要更平滑流量或严格滑动窗口时应增加专用算法。Redis key 使用 TTL 自动清理，无需
定时任务；多实例必须共享同一 Redis 逻辑数据库和 KeyPrefix。
