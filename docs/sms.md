# 短信发送

`sms` 包统一短信消息模型与发送接口，内置四种实现：

| 实现 | 用途 |
|---|---|
| `MemorySender` | 本地开发、单元测试、消息断言，不真正发送 |
| `AliyunSender` | 直连阿里云短信 OpenAPI（dysmsapi 2017-05-25） |
| `TencentSender` | 直连腾讯云短信 SendSms（2021-01-11，TC3-HMAC-SHA256） |
| `WebhookSender` | 对接自建网关或任意短信服务商代理，支持 HMAC 签名与重试 |

## 消息模型

```go
type Message struct {
    To        string            // 手机号，支持 13800138000 / +8613800138000 / 0086...
    SignName  string            // 短信签名
    Template  string            // 模板 CODE / 名称
    Params         map[string]string // 模板参数，如 {"code":"1234"}
    TemplateParams []string          // 有序模板参数（腾讯云等）
    Content        string            // 自由文本（与模板二选一）
    RequestID string            // 业务追踪 ID，Webhook 会放入 X-Request-ID
}
```

发送前统一校验：手机号规范化为 E.164、模板或内容至少一个、内容不超过 500 字、
模板参数键非空。手机号脱敏可直接使用 `sms.MaskPhone`（`138****8000`）。

## 阿里云直连

```go
sender, err := sms.NewAliyunSender(sms.AliyunConfig{
    AccessKeyID:     os.Getenv("ALIYUN_AK"),
    AccessKeySecret: os.Getenv("ALIYUN_SK"),
    SignName:        "我的应用",
    TemplateCode:    "SMS_123456",
    // Endpoint / RegionID 默认 dysmsapi.aliyuncs.com / cn-hangzhou
})
if err != nil {
    log.Fatal(err)
}

res, err := sender.Send(ctx, sms.Message{
    To:     "13800138000",
    Params: map[string]string{"code": "1234"},
})
// res.MessageID = BizId，res.RequestID = 阿里云 RequestId
```

- 自动完成 RPC 签名（HMAC-SHA1、参数排序、percentEncode、UTC Timestamp）。
- 国内 11 位号码自动去掉 `+86`，国际号码保留 E.164。
- 业务错误（如 `isv.BUSINESS_LIMIT_CONTROL`）返回 `*sms.ProviderError`，不重试；
  HTTP 5xx/429 才按 `MaxRetries` 退避重试。
- **默认不重试**：短信不是幂等操作，网络超时后重试可能导致重复发送；
  确需重试时显式设置 `MaxRetries`，并在业务侧接受至少一次语义。

## 通用 Webhook 网关

```go
sender, err := sms.NewWebhookSender(sms.WebhookConfig{
    URL:          "https://sms-gateway.internal/send",
    Secret:       os.Getenv("SMS_WEBHOOK_SECRET"),
    MaxRetries:   2,
    RetryBackoff: 200 * time.Millisecond,
})
```

网关收到 JSON：

```json
{
  "to": "+8613800138000",
  "sign_name": "我的应用",
  "template": "SMS_123456",
  "params": {"code": "1234"},
  "request_id": "req-1"
}
```

签名规则：`hex(HMAC-SHA256(secret, timestamp + "\n" + body))`，放在
`X-SMS-Signature`，时间戳放在 `X-SMS-Timestamp`（Unix 秒），可用来自证请求来源
并做重放窗口校验。返回 2xx 视为成功，消息 ID 从 `X-Message-ID` 或响应 JSON
`{"message_id":"..."}` 读取；5xx/429 与网络错误按指数退避重试，网关可依据
`request_id` 做幂等去重。429/5xx 带 `Retry-After` 时优先遵循（上限 5s）。

### 指标

```go
sender, _ := sms.NewWebhookSender(sms.WebhookConfig{
    URL:     gateway,
    Metrics: metrics.New(cfg.App.Name),
})
```

```text
app_sms_deliveries_total{provider="webhook",result="ok"} 100
app_sms_deliveries_total{provider="webhook",result="error"} 1
app_sms_duration_seconds_count{provider="webhook"} 101
app_sms_errors_total{provider="webhook",reason="http_5xx"} 1
```

原因：`http_4xx`、`http_5xx`、`rate_limited`、`timeout`、`canceled`、`transport`。

## 网关 URL SSRF 防护

如果短信网关 URL 可能由租户/运营配置：

```go
sender, err := sms.NewWebhookSender(sms.WebhookConfig{
    URL:                  gatewayURL,
    BlockPrivateNetworks: true,
})
```

也可用 `AllowedHosts` 限制目标域名（精确或 `*.example.com`），
`OnBlocked` 接收拒绝回调。启用任一网络策略后，
默认 HTTP Client 会拒绝回环、RFC1918、链路本地（含云元数据）、CGNAT、IPv6 ULA
和组播地址，并禁用环境代理。该选项不能与自定义 `Client` 同时使用；
内部网关需要访问私网时应保持关闭并改用域名白名单/网络策略。

## 腾讯云直连

```go
sender, err := sms.NewTencentSender(sms.TencentConfig{
    SecretID:   os.Getenv("TENCENT_SECRET_ID"),
    SecretKey:  os.Getenv("TENCENT_SECRET_KEY"),
    SdkAppID:   os.Getenv("TENCENT_SMS_SDK_APP_ID"),
    SignName:   "我的应用",
    TemplateID: "123456",
    Region:     "ap-guangzhou",
})
if err != nil {
    log.Fatal(err)
}
res, err := sender.Send(ctx, sms.Message{
    To:             "13800138000",
    TemplateParams: []string{"1234", "5"}, // 腾讯云模板参数按顺序
    RequestID:      "order-1",
})
```

- 自动完成 TC3-HMAC-SHA256 签名（CanonicalRequest、Credential Scope、签名链）；
- 手机号统一为 E.164（国内 +86）；
- 腾讯云模板参数是有序数组：优先使用 `TemplateParams`；未设置时按 `Params` 的
  数字键排序（`1,2,...`），非数字键按字典序，仅作为便捷兼容；
- `SessionContext` 使用 `Message.RequestID`，便于回执/日志关联；
- 默认不重试（短信非幂等）；可配置 `MaxRetries`，仅对 5xx/429/网络错误及
  `RequestLimitExceeded`/`InternalError` 重试；
- 业务错误返回 `*sms.ProviderError`（Code/Message），如日限额、模板非法；
- 腾讯云短信仅支持模板发送，`Content` 自由文本会返回 `ErrInvalidMessage`；
- `SdkAppID`、签名、模板 ID 必须在腾讯云控制台审核通过。

## 开发与测试

```go
sender := sms.NewMemorySender()
sent, _ := sender.Send(ctx, sms.Message{To: "13800138000", Content: "hello"})
last, _ := sender.Last()      // 断言最后一条
all := sender.Messages()      // 返回深拷贝
sender.Fail(errors.New("down")) // 模拟发送失败
```

## 接入建议

- AccessKey/Secret 通过环境变量或密钥管理注入，不要写进仓库；生产环境使用最小权限子账号。
- 验证码类短信：服务端生成 6 位数字，存哈希并设置 TTL，限制单手机号发送频率与每日上限，
  校验成功后原子删除；可结合 `captcha` 包防止刷短信。
- 日志中只记录脱敏手机号（`sms.MaskPhone`），不要打印完整号码、模板参数中的验证码。
- 为发送失败建立指标与告警；重要通知可落 Outbox 后由 Worker 异步发送，避免阻塞请求。
