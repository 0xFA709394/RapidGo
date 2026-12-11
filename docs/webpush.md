# Web Push（浏览器推送）

`webpush` 实现 Web Push 协议，可直接向浏览器 PushSubscription 推送 Service Worker
通知：

- VAPID（P-256 ES256 JWT）身份认证
- RFC 8291 `aes128gcm` 载荷加密（ECDH + HKDF + AES-128-GCM）
- TTL / Urgency / Topic 头
- 404/410 订阅失效识别与可选 5xx/429 重试

## 生成 VAPID 密钥

```go
publicKey, privateKey, err := webpush.GenerateVAPIDKeys()
// publicKey 下发给前端 applicationServerKey
// privateKey 保存在服务端密钥管理系统
```

两者均为 base64url；私钥 32 字节、公钥为未压缩 P-256 点（65 字节）。

## 初始化

```go
sender, err := webpush.New(webpush.Config{
    VAPIDPublicKey:  os.Getenv("VAPID_PUBLIC_KEY"),
    VAPIDPrivateKey: os.Getenv("VAPID_PRIVATE_KEY"),
    Subject:         "mailto:ops@example.com",
    TTL:             12 * time.Hour,
    Urgency:         "normal", // very-low/low/normal/high
    Topic:           "orders", // 可选，最多 32 字符
    MaxRetries:      1,
})
```

- `VAPIDPublicKey` 可省略，由私钥推导；提供时会校验一致性；
- `Subject` 必须是 `mailto:` 或 `https` 地址，供推送服务联系；
- 端点必须是 HTTPS。

## 订阅与发送

前端订阅后把 `endpoint`、`keys.p256dh`、`keys.auth` 保存到服务端：

```go
subscription := webpush.Subscription{
    Endpoint: sub.Endpoint,
    P256DH:   sub.Keys.P256DH,
    Auth:     sub.Keys.Auth,
}

result, err := sender.SendNotification(ctx, subscription, webpush.Notification{
    Title: "订单已支付",
    Body:  "订单 o-1 已支付成功",
    Icon:  "/icons/order.png",
    URL:   "/orders/o-1",
    Tag:   "order-o-1",
    Data:  map[string]any{"order_id": "o-1"},
})
```

也可以发送自定义 JSON/字节：

```go
_, err := sender.Send(ctx, subscription, []byte(`{"type":"sync","since":123}`))
```

`SendNotification` 只是把常用字段序列化为 JSON；Service Worker 的 `push` 事件中
`event.data.json()` 即可读取。

## 加密说明

每条消息会：

1. 生成临时 P-256 密钥，与订阅 `p256dh` 做 ECDH；
2. 用订阅 `auth` 做 HKDF 提取，派生 IKM/CEK/nonce；
3. AES-128-GCM 加密 payload + `0x02` 记录分隔符；
4. 发送 `Content-Encoding: aes128gcm` 的二进制体。

推送服务只负责转发密文，浏览器使用订阅私钥解密。payload 加密后总大小受 4096 字节
限制，超出返回 `ErrTooLarge`。

## 错误处理

```go
var pushErr *webpush.Error
if errors.Is(err, webpush.ErrGone) {
    // 404/410：用户已取消订阅或端点失效，删除本地订阅
} else if errors.As(err, &pushErr) {
    log.Warn("web push failed", "status", pushErr.Status, "msg", pushErr.Message)
}
```

- 404/410 返回 `ErrGone`，应清理订阅记录；
- 5xx/429/网络错误按 `MaxRetries` 重试；4xx 不重试；
- `ErrInvalidSubscription`：p256dh/auth 格式错误或端点非 HTTPS；
- `ErrInvalidConfig`：VAPID 密钥/Subject/Urgency/Topic 配置非法。

## 指标

```go
sender, _ := webpush.New(webpush.Config{
    VAPIDPublicKey:  pub,
    VAPIDPrivateKey: priv,
    Subject:         "mailto:ops@example.com",
    Metrics:         metrics.New(cfg.App.Name),
})
```

```text
app_webpush_deliveries_total{result="ok"} 100
app_webpush_deliveries_total{result="error"} 2
app_webpush_duration_seconds_count 102
app_webpush_errors_total{reason="subscription"} 1
app_webpush_errors_total{reason="timeout"} 0
```

失败原因：`subscription`（endpoint/密钥非法）、`canceled`、`timeout`、`error`。

## SSRF 防护

```go
sender, err := webpush.New(webpush.Config{
    VAPIDPublicKey:       publicKey,
    VAPIDPrivateKey:      privateKey,
    Subject:              "mailto:ops@example.com",
    BlockPrivateNetworks: true,
})
```

也可用 `AllowedHosts` 限制 Push endpoint 的目标域名（精确或 `*.example.com`），
`OnBlocked` 接收拒绝回调。
启用网络策略后默认 HTTP Client 会拒绝内网/链路本地/CGNAT 目标并禁用环境代理；
该选项不能与自定义 `HTTPClient` 同时使用。自建推送网关访问私网时应保持关闭并采用网络白名单。

## 安全建议

- VAPID 私钥等同于推送身份，必须保密、定期轮换；
- `Subject` 使用真实可联系地址，部分推送服务会校验；
- 端点由浏览器提供但仍应限制为 HTTPS；如端点可能被篡改，启用
  `BlockPrivateNetworks` 拒绝回环/私网/链路本地/CGNAT 地址，防止 SSRF；
- 通知内容可能展示在锁屏，敏感信息放业务接口按权限获取；
- 订阅端点会过期，发送失败时按 `ErrGone` 清理；
- 浏览器推送不保证送达，关键通知应同时提供站内消息/邮件等兜底。
