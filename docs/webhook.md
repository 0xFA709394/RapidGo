# Webhook HMAC 验签

`webhook` 用于支付、订单、物流和开放平台的回调安全接入，提供 HMAC-SHA256 签名、
常量时间比较、时间戳重放窗口及 Body 恢复中间件。

## 签名规则

普通请求体签名：

```go
signature := webhook.Sign(secret, payload)
err := webhook.Verify(secret, payload, signature)
```

带时间戳时，签名内容统一为 `timestamp + "." + payload`：

```go
timestamp := strconv.FormatInt(time.Now().Unix(), 10)
signature := webhook.SignTimestamp(secret, timestamp, payload)

request.Header.Set("X-Webhook-Timestamp", timestamp)
request.Header.Set("X-Webhook-Signature", signature)
```

Verify 接受 64 位十六进制裸哈希，以及 `sha256=`、`v1=` 前缀。时间戳支持 Unix 秒和
RFC3339，过期及过远未来时间都会被拒绝。密钥应存放在环境变量或密钥管理系统中，
不要硬编码进仓库或与第三方共用其他服务的密钥。

## HTTP 中间件

```go
router.POST("/webhooks/payments", handler.PaymentCallback,
    webhook.HMAC(os.Getenv("PAYMENT_WEBHOOK_SECRET"), webhook.Options{
        SignatureHeader: "X-Webhook-Signature",
        TimestampHeader: "X-Webhook-Timestamp",
        Tolerance:       5 * time.Minute,
        MaxBodyBytes:    1 << 20,
    }),
)
```

SignatureHeader 默认 `X-Webhook-Signature`，MaxBodyBytes 默认 1 MiB。TimestampHeader
为空时只验证请求体；配置后默认重放容忍窗口为 5 分钟。签名无效统一返回 HTTP 401 /
业务码 40100，超限返回 413，业务 Handler 不会执行。

验签成功后中间件恢复原始 Body，后续可正常调用 `c.Bind(&request)`。应直接挂载到
Webhook 路由，不要用于需要读取压缩包或超大文件的接口。

## 重放与业务幂等

时间戳只能限制重放时间窗口，不能阻止同一请求在窗口内重复发送。Webhook 业务必须
根据 provider 的事件 ID 幂等：

1. 在数据库为 `provider + event_id` 建唯一约束。
2. 在同一事务中写入事件消费记录和业务状态。
3. 唯一键冲突表示已处理，返回成功避免 provider 继续重试。
4. 不可重复的状态推进使用条件更新，例如只允许 `pending -> paid`。

处理成功后应尽快返回 2xx，耗时操作通过 Outbox/MQ 异步执行。对永久格式错误记录原因，
避免无限重试；对数据库或下游临时故障可返回 5xx，让 provider 按规则重新投递。

不同 provider 的签名 Header 和拼接规则可能不同。当前实现对应上述 RapidGo 通用规则；
接入 Stripe、GitHub 等特定格式时，可复用 `Sign`/`Verify` 的常量时间校验，按 provider
规范解析其签名 Header。

## 出站 Webhook 发送

`webhook.Sender` 用于把平台事件可靠地推送给第三方或内部服务，签名规则与入站中间件一致：

```go
sender, err := webhook.NewSender(webhook.SenderConfig{
    URL:          "https://partner.example.com/webhooks/orders",
    Secret:       os.Getenv("ORDER_WEBHOOK_SECRET"),
    MaxRetries:   3,
    RetryBackoff: 200 * time.Millisecond,
})
if err != nil {
    return err
}

delivery, err := sender.SendJSON(ctx, map[string]any{
    "event":    "order.paid",
    "order_id": "o-1",
})
```

接收方用相同 Header 验签：

```go
router.POST("/webhooks/orders", h.HandleOrder,
    webhook.HMAC(os.Getenv("ORDER_WEBHOOK_SECRET"), webhook.Options{
        SignatureHeader: "X-Webhook-Signature",
        TimestampHeader: "X-Webhook-Timestamp",
    }),
)
```

### 指标

```go
sender, _ := webhook.NewSender(webhook.SenderConfig{
    URL:     endpoint,
    Metrics: metrics.New(cfg.App.Name),
})
```

```text
app_webhook_deliveries_total{result="ok"} 100
app_webhook_deliveries_total{result="error"} 2
app_webhook_delivery_duration_seconds_count 102
app_webhook_attempts_count 102
```

- 成功 2xx 记 `ok`，最终失败记 `error`；
- 耗时包含全部重试与等待；
- attempts 直方图记录实际尝试次数；
- 仅记录目标为配置的 webhook，不包含 payload。

## SSRF 防护

如果 Webhook URL 可能由租户或用户配置，应启用：

```go
sender, err := webhook.NewSender(webhook.SenderConfig{
    URL:                  userProvidedURL,
    BlockPrivateNetworks: true,
    AllowedHosts:         []string{"*.partner.example.com"},
})
```

启用后默认 HTTPClient 会拒绝回环、私网、链路本地（含云元数据）、CGNAT、IPv6 ULA
和组播地址，并禁用环境代理。该选项不能与自定义 `HTTPClient` 同时使用，避免产生
“看似防护但实际未生效”的配置；需要自定义 Transport 时应自行实现同等拨号策略。
仅配置 URL 白名单仍建议保留，作为应用层第二道防线。
`OnBlocked(host, reason)` 可把拒绝目标接入安全事件/审计。

### 请求头与重试

| Header | 说明 |
|---|---|
| `X-Webhook-ID` | 每次投递唯一的 UUID，重试保持不变，可用于接收方幂等 |
| `X-Webhook-Timestamp` | Unix 秒，参与签名 |
| `X-Webhook-Signature` | `HMAC-SHA256(secret, timestamp + "." + body)` |

- 5xx、429 与网络错误按 `MaxRetries` 指数退避重试；4xx 视为明确拒绝，不重试；
- 429/503 带 `Retry-After` 时优先遵循（上限 5s），避免继续冲击接收方；
- 同一投递的 ID 与时间戳在重试间保持不变；接收方可按 ID 去重。
- 成功返回 `Delivery{ID, Timestamp, Status, Attempts}`。
- 失败返回 `*DeliveryError`：`Status=0` 表示网络错误；HTTP 拒绝可用
  `errors.Is(err, webhook.ErrRejected)` 判断，并读取 `Status`/`Body`/`Attempts`。
- 额外 `Headers` 不会覆盖 ID/签名/时间戳等安全头；`SignatureHeader` 等可配置以兼容
  接收方已有约定。
- 响应体最多读取 4 KiB 作为错误信息，避免恶意接收方占用内存。

### 可靠性建议

- 重要事件优先走 Outbox + Worker 异步投递，HTTP 请求只负责落库，避免第三方超时拖垮主流程。
- 为接收方提供可重放的事件 ID，并按 `X-Webhook-ID` 做幂等；失败进入重试队列/死信。
- 密钥按接收方隔离，定期轮换；生产环境必须使用 HTTPS。
- 发送前校验目标 URL（防止 SSRF），不要把用户可控 URL 直接传给 Sender。
