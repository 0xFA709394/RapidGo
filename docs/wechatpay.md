# 微信支付 API v3

`wechatpay` 实现微信支付 API v3 的服务端能力：

- 商户请求签名（`WECHATPAY2-SHA256-RSA2048`）
- JSAPI/小程序下单、Native 扫码下单
- 查询订单、关闭订单
- 申请退款、查询退款
- JSAPI 前端调起支付参数签名
- 支付结果通知验签 + `AEAD_AES_256_GCM` 解密
- 微信支付平台证书响应/通知验签

当前覆盖支付主链路与退款；分账、账单下载等可按同一签名机制扩展。

## 初始化

```go
client, err := wechatpay.New(wechatpay.Config{
    MchID:        os.Getenv("WECHAT_MCH_ID"),
    AppID:        os.Getenv("WECHAT_APP_ID"),
    SerialNo:     os.Getenv("WECHAT_CERT_SERIAL"),
    PrivateKeyPEM: string(merchantKey), // apiclient_key.pem
    APIv3Key:     os.Getenv("WECHAT_API_V3_KEY"), // 32 字节
    PlatformCertPEM: string(platformCert), // 微信支付平台证书，用于通知验签
    // Endpoint 默认 https://api.mch.weixin.qq.com
    Timeout: 10 * time.Second,
})
```

- 商户私钥用于请求签名与 JSAPI `paySign`；
- APIv3 密钥用于通知资源解密，必须 32 字节；
- 平台证书用于验证微信支付响应/通知签名；不配置时无法验签通知；
- 生产环境必须 HTTPS，密钥/证书通过密钥管理注入。

## JSAPI 下单

```go
order := wechatpay.JSAPIOrder{
    Description: "订单 o-1",
    OutTradeNo:  "o-1",
    NotifyURL:   "https://api.example.com/pay/notify",
    Amount:      wechatpay.Amount{Total: 100, Currency: "CNY"}, // 单位：分
}
order.Payer.OpenID = "user-openid"

prepay, err := client.CreateJSAPI(ctx, order)
params, err := client.JSAPIParams(prepay.PrepayID)
// 把 params 返回前端 wx.requestPayment(params)
```

`JSAPIParams` 返回 `appId/timeStamp/nonceStr/package/signType/paySign`，签名原文为：

```
appId\ntimeStamp\nnonceStr\npackage\n
```

## Native 扫码

```go
native, err := client.CreateNative(ctx, wechatpay.NativeOrder{
    Description: "订单 o-2",
    OutTradeNo:  "o-2",
    NotifyURL:   "https://api.example.com/pay/notify",
    Amount:      wechatpay.Amount{Total: 100},
})
// native.CodeURL 生成二维码
```

## 查询与关闭

```go
tx, err := client.QueryOrder(ctx, "o-1")
if tx.TradeState == "SUCCESS" { ... }

err = client.CloseOrder(ctx, "o-1") // 已支付订单不能关闭，应退款
```

- 金额单位均为分，需与业务金额严格对应；
- `out_trade_no` 由业务生成并保证幂等，重试下单时复用；
- 下单成功不代表支付成功，以查询或通知的 `trade_state` 为准。

## 支付结果通知

```go
func (h *PayHandler) Notify(c *httpx.Ctx) error {
    body, err := io.ReadAll(io.LimitReader(c.R.Body, 1<<20))
    if err != nil { ... }
    notification, err := h.WeChat.VerifyNotification(c.R.Header, body)
    if err != nil {
        // 验签/解密失败返回 4xx，不要返回 SUCCESS
        return errorsx.New(errorsx.CodeUnauthorized, "invalid notification")
    }
    // notification.Plaintext 为解密后的 JSON，可按 out_trade_no 做幂等更新
    var tx wechatpay.Transaction
    if err := json.Unmarshal(notification.Plaintext, &tx); err != nil { ... }

    // 处理成功后必须返回微信要求的成功响应
    return c.JSON(http.StatusOK, map[string]string{"code": "SUCCESS", "message": "成功"})
}
```

- 必须使用**原始请求体**验签，不能先 Bind 再序列化；
- 通知会被重复投递，业务按 `out_trade_no`/`transaction_id` 幂等；
- 处理失败返回 5xx，微信会按策略重试；永久格式错误返回 4xx；
- 通知金额、商户号、AppID 应与本地订单核对，防止伪造/串单；
- 通知成功后仍建议主动查询一次最终状态或依赖对账。

## 退款

```go
refund, err := client.CreateRefund(ctx, wechatpay.RefundRequest{
    OutTradeNo:  "order-1",
    OutRefundNo: "refund-1", // 商户退款单号，重试必须复用
    Reason:      "商品质量问题",
    NotifyURL:   "https://example.com/wechat/refund-notify",
    Amount: wechatpay.RefundAmount{
        Total:  100, // 原订单金额（分）
        Refund: 40,  // 本次退款金额（分）
    },
})
// refund.Status: PROCESSING / SUCCESS / CLOSED / ABNORMAL

query, err := client.QueryRefund(ctx, "refund-1")
```

- `out_refund_no` 是幂等键：网络超时后用同一退款单号重试，不要生成新单号；
- `Refund` 必须大于 0 且不超过 `Total`；金额单位为分；
- `FundsAccount` 可选 `AVAILABLE`（可用余额）/`UNSETTLED`（未结算资金）；
- `NotifyURL` 可选；退款通知同样需验签/解密，并核对 `out_refund_no`、金额；
- 收到 `PROCESSING` 时应查询或等待通知，不要仅凭申请响应判断退款成功；
- 退款成功后原订单不可再关闭，业务状态机应记录退款单与金额。

## 错误处理

```go
var apiErr *wechatpay.APIError
if errors.As(err, &apiErr) {
    log.Warn("wechat api error", "status", apiErr.Status, "code", apiErr.Code, "msg", apiErr.Message)
}
```

- `ErrSignature`：请求/响应/通知签名不匹配；
- `ErrExpired`：时间戳超出容忍窗口（默认 5 分钟）；
- `ErrDecrypt`：通知密文解密失败；
- `ErrInvalidConfig`：密钥、证书、APIv3Key 或端点非法；
- 网络错误原样包装，是否重试由业务决定（下单等写操作不要盲目重试）。

## 安全建议

- 商户私钥、APIv3 密钥、平台证书不要提交仓库或下发客户端；
- 平台证书会轮换，生产应支持多证书/按 `Wechatpay-Serial` 选择；
- 校验 `mchid`、`appid`、金额、订单号与本地订单一致；
- 不要把微信通知当作用户已支付的前端凭据，服务端状态机以通知/查询为准；
- 所有支付接口调用记录审计日志，但不要记录私钥、APIv3 密钥和完整签名。
