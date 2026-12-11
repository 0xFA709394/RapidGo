# 推送通知（FCM HTTP v1）

`push` 提供推送抽象与 Firebase Cloud Messaging HTTP v1 实现，适合 Android、Web
以及经 FCM 转发的 iOS 通知。支持单设备 token、topic、通知/数据消息、高优先级、
声音与角标。

## 初始化

在 Firebase 控制台创建服务账号，下载 JSON，通过环境变量或密钥管理注入：

```go
credentials, err := os.ReadFile(os.Getenv("FCM_CREDENTIALS_FILE"))
sender, err := push.NewFCM(push.FCMConfig{
    CredentialsJSON: credentials,
    // ProjectID 默认取 JSON 中的 project_id
    Timeout:    10 * time.Second,
    MaxRetries: 0, // 默认不重试，避免重复通知
})
```

也可用 `CredentialsFile` 直接指定路径。`Endpoint`、`TokenURL` 可覆盖，便于测试或代理；
生产环境保持默认 `https://fcm.googleapis.com` 与 Google OAuth 端点。

## 发送

```go
res, err := sender.Send(ctx, push.Message{
    Token:        "device-token",
    Title:        "订单已支付",
    Body:         "订单 o-1 已支付成功",
    ImageURL:     "https://cdn.example.com/order.png",
    Data:         map[string]string{"order_id": "o-1", "route": "/orders/o-1"},
    Sound:        "default",
    Badge:        intPtr(1),
    HighPriority: true,
})
// res.MessageID = FCM 返回的 projects/.../messages/...
```

- `Token` 与 `Topic` 必须二选一；topic 适合群发/订阅；
- `Title`、`Body`、`Data` 至少一个；
- `Data` 值必须是字符串（FCM 限制），客户端按需解析；
- 序列化后超过 4 KiB 返回 `ErrMessageTooLarge`；
- `HighPriority` 对应 Android high priority 与 APNs 立即投递。

## OAuth2 与 token 缓存

- 使用服务账号私钥签发 RS256 JWT，换取 `firebase.messaging` scope 的 access token；
- access token 在过期前 30 秒内复用，避免每条消息都请求 OAuth；
- FCM 返回 401 时自动刷新 token 并重试一次；
- 并发发送共享同一 token 缓存（互斥保护）。

## 重试与错误

```go
var pe *push.ProviderError
if errors.As(err, &pe) {
    log.Warn("push failed", "provider", pe.Provider, "status", pe.Status, "code", pe.Code, "msg", pe.Message)
}
```

- `MaxRetries` 默认 0：推送不是幂等操作，网络超时后重试可能导致重复通知；
- 需要重试时设置 `MaxRetries` 与 `RetryBackoff`，只对 5xx/429/网络错误重试；
- 4xx 不重试；401 有单独的一次 token 刷新；
- `ErrInvalidMessage`、`ErrInvalidConfig`、`ErrMessageTooLarge` 可直接用
  `errors.Is` 判断。

## 开发与测试

```go
sender := push.NewMemorySender()
_, _ = sender.Send(ctx, push.Message{Token: "dev", Body: "hello"})
last, _ := sender.Last()
sender.Fail(errors.New("down")) // 模拟发送失败
```

`MemorySender` 会校验消息并深拷贝保存，适合单元测试断言；生产环境使用 `FCMSender`。

## 设备 token 与安全

- 设备 token 由客户端上报，必须绑定到当前登录用户，并在退出登录/换设备时解绑；
- 服务账号 JSON 等同于高权限凭据，不要下发到客户端、不要提交仓库；
- 通知内容可能出现在锁屏，敏感信息放 `Data` 并在客户端解密/鉴权后展示；
- 发送前校验业务权限，避免用 topic 广播敏感数据；
- 客户端收到通知后仍要按业务接口校验最新状态，通知不是最终一致的数据源；
- FCM 的 `Data` 是明文传输（TLS 之外由客户端处理），不要放长期密钥。

## 与其他能力组合

- 通知发送失败可落 Outbox，由 Worker 异步重试，避免阻塞业务请求；
- 大批量 topic 推送建议异步任务并观察 FCM 配额/错误率；
- 需要 iOS 原生 APNs 直连、Web Push 或华为/小米通道时，实现 `push.Sender`
  接口接入对应服务，业务代码不变。
