# Stripe 支付

`stripe` 提供 Stripe 核心支付 API：

- PaymentIntent 创建、查询、确认、捕获、取消
- 退款创建与查询
- Webhook `Stripe-Signature` HMAC-SHA256 验证
- 幂等键、API 版本、可选 429/5xx 重试

## 初始化

```go
client, err := stripe.New(stripe.Config{
    SecretKey:     os.Getenv("STRIPE_SECRET_KEY"),
    WebhookSecret: os.Getenv("STRIPE_WEBHOOK_SECRET"),
    APIVersion:    "2024-06-20", // 可选，固定 API 版本
    // Endpoint 默认 https://api.stripe.com/v1
    Timeout: 20 * time.Second,
})
```

金额使用最小货币单位（如 USD 分、JPY 元）；币种小写三字母。

## PaymentIntent

```go
intent, err := client.CreatePaymentIntent(ctx, stripe.PaymentIntentParams{
    Amount:                  1999,
    Currency:                "usd",
    Customer:                "cus_123",
    Description:             "Order o-1",
    AutomaticPaymentMethods: true,
    Metadata:                map[string]string{"order_id": "o-1"},
    IdempotencyKey:          "order-o-1-create",
})
// intent.ClientSecret 交给前端 Stripe.js 确认

intent, err = client.RetrievePaymentIntent(ctx, intent.ID)
intent, err = client.CapturePaymentIntent(ctx, intent.ID, 1999, "capture-o-1")
intent, err = client.CancelPaymentIntent(ctx, intent.ID, "cancel-o-1")
```

- `Confirm` 为 true 时服务端直接确认（需已提供 payment_method）；
- `CaptureMethod: "manual"` 先授权后捕获；捕获金额不超过授权金额；
- 跳转类支付方式（如 3DS）需要 `return_url` 并由前端完成确认，本客户端覆盖常见
  API 调用，不替代 Stripe.js/移动端 SDK；
- 写操作建议总是携带稳定 `IdempotencyKey`，网络超时重试才不会重复扣款。

## 退款

```go
refund, err := client.CreateRefund(ctx, stripe.RefundParams{
    PaymentIntent:  "pi_123",
    Amount:         500, // 0/省略表示全额
    Reason:         "requested_by_customer",
    Metadata:       map[string]string{"case": "r-1"},
    IdempotencyKey: "refund-pi_123-500",
})
refund, err = client.RetrieveRefund(ctx, refund.ID)
```

## Webhook

```go
func (h *Handler) StripeWebhook(c *httpx.Ctx) error {
    body, err := io.ReadAll(c.R.Body)
    if err != nil { return err }
    event, err := h.Stripe.VerifyWebhook(body, c.R.Header.Get("Stripe-Signature"), 5*time.Minute)
    if err != nil {
        return errorsx.New(errorsx.CodeUnauthorized, "invalid stripe signature")
    }
    switch event.Type {
    case "payment_intent.succeeded":
        var intent stripe.PaymentIntent
        if err := json.Unmarshal(event.Data.Object, &intent); err != nil { ... }
        // 按 event.ID 幂等处理，并与本地订单金额/币种核对
    }
    return c.NoContent()
}
```

- 必须使用**原始请求体**验签，不能先 Bind 再序列化；
- `Stripe-Signature` 含时间戳和多个 v1 签名，任意一个匹配即可；
- 默认容忍窗口 5 分钟；过期/未来时间戳拒绝；
- Stripe 会重复投递事件，按 `event.ID` 做消费幂等（可用 inbox）；
- 事件对象金额、币种、PaymentIntent 与本地订单核对，防止串单；
- Webhook 返回 2xx 表示接收成功；处理失败返回 5xx 让 Stripe 重试。

## 错误与重试

```go
var apiErr *stripe.APIError
if errors.As(err, &apiErr) {
    log.Warn("stripe error", "status", apiErr.Status, "code", apiErr.Code,
        "param", apiErr.Param, "msg", apiErr.Message)
}
```

- 4xx 不自动重试；429/5xx/网络错误可按 `MaxRetries` 重试；
- 重试写操作必须复用 `IdempotencyKey`，否则可能重复创建；
- `ErrInvalidSignature`/`ErrExpiredSignature` 表示 Webhook 验签失败。

## 安全建议

- Secret Key 与 Webhook Secret 只存服务端密钥管理，不写日志/仓库；
- 使用 restricted key 最小权限，测试与生产密钥隔离；
- 前端只拿 publishable key 与 `client_secret`，绝不接触 secret key；
- Webhook 端点做限流、原始体大小限制与来源校验；
- 金额/币种/订单号以服务端为准，不信任前端提交的金额；
- 关键支付状态以 Webhook + 主动查询双确认，并记录审计日志。
