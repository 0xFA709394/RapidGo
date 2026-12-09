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
