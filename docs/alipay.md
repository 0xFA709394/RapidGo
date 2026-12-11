# 支付宝开放平台（RSA2）

`alipay` 实现支付宝 RSA2 签名与常用支付能力：

- 电脑网站支付（`alipay.trade.page.pay`）跳转 URL
- APP 支付 `orderString`
- 当面付/扫码预下单（`alipay.trade.precreate`）
- 交易查询、关闭、退款
- 同步响应验签
- 异步通知验签

> 金额统一使用字符串元（如 `"0.01"`），最多两位小数；仅支持 RSA2。

## 初始化

```go
client, err := alipay.New(alipay.Config{
    AppID:         os.Getenv("ALIPAY_APP_ID"),
    PrivateKeyPEM: string(appPrivateKey), // 应用私钥
    PublicKeyPEM:  string(alipayPublicKey), // 支付宝公钥
    NotifyURL:     "https://api.example.com/pay/alipay/notify",
    // Endpoint 默认 https://openapi.alipay.com/gateway.do
    Timeout: 10 * time.Second,
})
```

- `PrivateKeyPEM` / `PublicKeyPEM` 也支持 `...File` 路径；
- 时间戳默认使用 GMT+8；
- 生产环境必须 HTTPS；
- 私钥/公钥通过密钥管理注入，不能下发客户端或提交仓库。

## 电脑网站支付

```go
url, err := client.PagePayURL(ctx, alipay.PagePayRequest{
    OutTradeNo: "o-1",
    TotalAmount: "0.01",
    Subject:    "订单 o-1",
    ReturnURL:  "https://www.example.com/pay/return",
    NotifyURL:  "https://api.example.com/pay/alipay/notify",
})
// 302 到 url，或在页面中跳转
```

默认 `product_code=FAST_INSTANT_TRADE_PAY`，可通过 `ProductCode` 覆盖。

## APP 支付

```go
orderString, err := client.AppPayOrderString(ctx, alipay.AppPayRequest{
    OutTradeNo: "o-2",
    TotalAmount: "1.00",
    Subject:    "APP 订单",
})
// 交给支付宝客户端 SDK
```

`product_code` 固定为 `QUICK_MSECURITY_PAY`。

## 当面付 / 扫码

```go
pre, err := client.Precreate(ctx, alipay.PrecreateRequest{
    OutTradeNo: "o-3",
    TotalAmount: "0.01",
    Subject:    "扫码支付",
})
// pre.QRCode 生成二维码
```

## 查询、关闭、退款

```go
tx, err := client.Query(ctx, "o-1")
if tx.TradeStatus == "TRADE_SUCCESS" { ... }

err = client.Close(ctx, "o-1")

refund, err := client.Refund(ctx, alipay.RefundRequest{
    OutTradeNo:   "o-1",
    OutRequestNo: "r-1",
    RefundAmount: "0.01",
})
```

- 下单/退款等写操作不要盲目重试，使用 `out_trade_no` / `out_request_no` 幂等；
- 支付成功以查询/通知的 `trade_status` 为准；
- 退款金额不能超过订单金额，最终以支付宝返回 `fund_change` 为准。

## 异步通知

```go
func (h *PayHandler) Notify(c *httpx.Ctx) error {
    if err := c.R.ParseForm(); err != nil {
        return c.JSON(http.StatusBadRequest, "fail")
    }
    notify, err := h.Alipay.VerifyNotify(c.R.PostForm)
    if err != nil {
        return c.JSON(http.StatusBadRequest, "fail")
    }
    // 核对 app_id/out_trade_no/total_amount/seller_id 与本地订单
    if notify.TradeStatus == "TRADE_SUCCESS" || notify.TradeStatus == "TRADE_FINISHED" {
        // 幂等更新订单状态
    }
    // 支付宝要求纯文本 success，不能用 JSON 包装
    return c.Stream(httpx.StreamOptions{
        ContentType:   "text/plain; charset=utf-8",
        ContentLength: int64(len(alipay.NotifySuccess)),
    }, strings.NewReader(alipay.NotifySuccess))
}
```

- 通知是 form-urlencoded，必须用 `ParseForm` 后的 `PostForm` 验签；
- `VerifyNotify` 校验 RSA2 签名及 `app_id`；
- 同一订单可能重复通知，业务按 `out_trade_no`/`trade_no` 幂等；
- 金额、卖家 ID、应用 ID 必须与本地订单核对；
- 处理成功返回 `success`（纯文本），失败返回其他内容让支付宝重试。

## 签名范围

- **请求/页面/APP 下单签名**：按支付宝文档剔除 `sign`，保留 `sign_type`，按参数名升序拼接；
- **异步通知验签**：剔除 `sign` 与 `sign_type` 后拼接；
- 同步响应验签直接对 `xxx_response` / `error_response` 的原始 JSON 节点验签。

## 同步响应验签

所有同步 API 响应都会：

1. 取 `xxx_response` / `error_response` 原始 JSON 节点；
2. 使用支付宝公钥验证 `sign`；
3. 校验 `code == 10000`，否则返回 `*APIError{Code,Msg,SubCode,SubMsg}`。

验签失败返回 `ErrSignature`，不会把未验签数据交给业务。

## 错误与安全

- `ErrInvalidConfig`：密钥/公钥/AppID/端点非法；
- `ErrSignature`：响应或通知签名无效；
- `ErrAppID`：通知 app_id 与配置不一致；
- `APIError`：支付宝业务错误；
- 不要记录私钥、完整签名或用户支付敏感信息；
- 回调接口应限制请求体大小、做幂等和金额核对，并对失败告警；
- 建议配合对账任务，不能只依赖异步通知。
