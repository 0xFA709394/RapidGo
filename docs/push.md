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

## APNs 直连（iOS）

`APNsSender` 使用基于 token 的 APNs HTTP/2 认证，直接向 Apple 推送，不经过 FCM：

```go
keyPEM, err := os.ReadFile("AuthKey_ABC123.p8")
sender, err := push.NewAPNs(push.APNsConfig{
    KeyID:         "ABC123",
    TeamID:        "TEAM123456",
    Topic:         "com.example.app", // Bundle ID
    PrivateKeyPEM: string(keyPEM),    // 或用 PrivateKeyFile
    // Endpoint 默认生产环境；沙箱使用 https://api.sandbox.push.apple.com
    MaxRetries: 1,
})
```

- 使用 ES256 JWT（`iss=TeamID`、`kid=KeyID`），provider token 缓存 50 分钟；
- HTTP/2 由 Go 默认 Transport 自动协商；若经过代理，必须支持 h2；
- 仅支持设备 token 目标；`Message.Topic` 用于 FCM，APNs 的 topic 在 Sender 配置；
- 纯数据/后台消息自动使用 `apns-push-type: background` 并写入
  `aps.content-available=1`；
- 有标题/正文时 `apns-push-type: alert`，`HighPriority` 对应 `apns-priority: 10`；
- `ImageURL` 会写入 `aps.mutable-content=1` 和自定义 `image` 字段，需要客户端
  Notification Service Extension 处理图片；
- 403 `ExpiredProviderToken` 自动刷新 token 后重试一次；410 `BadDeviceToken` 等
  永久错误不重试；429/5xx/网络错误按 `MaxRetries` 重试；
- 返回 `Result.MessageID` 来自响应头 `apns-id`。

APNs 沙箱与生产环境证书/密钥相同但 endpoint 不同，客户端 token 也不互通：

```go
Endpoint: "https://api.sandbox.push.apple.com"
```

## 多通道

`push.Sender` 接口允许业务按设备平台选择实现：

```go
type Router struct {
    FCM  push.Sender
    APNs push.Sender
}

func (r *Router) Send(ctx context.Context, platform string, msg push.Message) (push.Result, error) {
    switch platform {
    case "ios":
        return r.APNs.Send(ctx, msg)
    default:
        return r.FCM.Send(ctx, msg)
    }
}
```

也可以把 FCM 作为 Android/Web 通道，APNs 作为 iOS 通道，或在网关层统一选择。
