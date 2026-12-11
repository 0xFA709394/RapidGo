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

## 代理头信任边界

`ClientIPFrom(r, trustProxy)` 可明确是否信任 X-Forwarded-For / X-Real-IP；false 时只使用
RemoteAddr，避免客户端伪造限流身份。新部署建议使用显式配置：

```go
limiter := middleware.RateLimitPerIPWithOptions(middleware.PerIPRateLimitOptions{
    Rate: 10, Burst: 20, IdleTTL: 10 * time.Minute,
    TrustProxy: false, // 直接暴露服务、客户端可自由设置代理头时。
})
```

只有可信反向代理会清洗并覆盖客户端提交的代理头时，才设置 TrustProxy=true。该布尔值
表示信任整个直接上游，不提供 CIDR 逐跳验证；多层代理仍应由接入层形成可信的单一真实
客户端地址。旧 ClientIP 和 RateLimitPerIP 为兼容保留信任代理头行为，新代码应明确选择。

RedisRateLimit 可通过自定义 KeyFunc 使用同一边界：

```go
KeyFunc: func(r *http.Request) string {
    return "ip:" + middleware.ClientIPFrom(r, false)
}
```

## 内存限流条目生命周期

单机 `RateLimitPerIP(rate, burst, idleTTL)` 使用按 IP 的内存令牌桶，idleTTL 默认 10 分钟。
空闲条目在请求处理时惰性清理，检查间隔最多 1 分钟、短 TTL 时按 TTL 检查，不再为每个
中间件启动常驻清理 goroutine。条目过期后再次访问会创建新的令牌桶。

完全没有请求时不会执行清理，但也不会产生新的限流状态，后续请求会触发回收。该实现只
管理当前进程，多实例不能共享额度；客户端 IP 的代理头信任边界仍应由部署方明确配置。

## 内置令牌桶

`ratelimit` 是框架自带的令牌桶实现，已替代 `golang.org/x/time/rate`，供 HTTP/gRPC
限流与 IM 上行限流复用：

```go
limiter := ratelimit.NewLimiter(ratelimit.Limit(10), 20) // 10/s，突发 20
if !limiter.Allow() {
    // 429 / ResourceExhausted
}
```

- `NewLimiter(limit, burst)`：初始令牌为 burst；
- `Allow()` / `AllowN(now, n)`：非阻塞扣减；
- `ReserveN(now, n)`：返回需要等待的时长（不阻塞）；
- `SetLimit` / `SetBurst`：运行期调整；
- `Every(time.Second)`、`Inf` 便捷构造；
- 实现为互斥锁保护的浮点令牌桶，支持低速率（如 0.001/s）。

HTTP 的 `middleware.RateLimit`、按 IP 限流、gRPC unary/stream 限流和 IM 每用户上行
限流均使用该实现；多实例全局限流仍推荐 `middleware.RedisRateLimit`。

限流指标：

```go
middleware.RateLimitWithMetrics(10, 20, m)
middleware.RedisRateLimit(client, middleware.RedisRateLimitOptions{Metrics: m})
```

```text
app_rate_limit_rejections_total{scope="local",reason="limit"} 3
app_rate_limit_rejections_total{scope="redis",reason="limit"} 5
app_rate_limit_rejections_total{scope="redis",reason="error"} 0
```
