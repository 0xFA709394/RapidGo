# 微信小程序服务端

`wechat` 提供小程序登录与服务端 API：

- `Code2Session`：`wx.login` code 换 openid/unionid/session_key
- `DecryptUserData`：AES-128-CBC 解密用户数据并校验 watermark.appid
- `AccessToken`：access_token 缓存与提前刷新
- `SendSubscribeMessage`：订阅消息（token 失效自动刷新重试一次）
- `GetPhoneNumber`：手机号快速验证 code 换手机号

## 初始化

```go
client, err := wechat.New(wechat.Config{
    AppID:     os.Getenv("WECHAT_MINIPROGRAM_APPID"),
    AppSecret: os.Getenv("WECHAT_MINIPROGRAM_SECRET"),
    // Endpoint 默认 https://api.weixin.qq.com
    Timeout: 10 * time.Second,
})
```

小程序 AppSecret 只能保存在服务端；不要下发给客户端或写入日志。

## 登录

```go
session, err := client.Code2Session(ctx, code)
if err != nil {
    var apiErr *wechat.APIError
    if errors.As(err, &apiErr) && apiErr.Code == 40029 {
        return errorsx.New(errorsx.CodeUnauthorized, "invalid wx code")
    }
    return err
}
// session.OpenID / UnionID / SessionKey
```

- `code` 一次性、短有效期；不要重复使用；
- `SessionKey` 是解密用户数据的密钥，只应保存在服务端会话中；
- openid 是应用内唯一，unionid 需绑定开放平台后才有；
- 建议用 openid 建立本地用户，绑定手机号/ UnionID 时注意账号合并策略。

## 解密用户数据

```go
plaintext, err := client.DecryptUserData(session.SessionKey, encryptedData, iv)
if err != nil { // ErrDecrypt
    return err
}
```

- 使用 AES-128-CBC + PKCS#7；
- 校验 JSON 中 `watermark.appid` 必须等于当前小程序 AppID，防止跨小程序数据注入；
- 解密结果包含昵称/头像等，仍需按业务做内容安全与脱敏；
- 新版头像昵称建议使用 `wx.getUserProfile`/头像昵称填写能力，不要把旧接口当唯一来源。

## Access Token 与订阅消息

```go
err := client.SendSubscribeMessage(ctx, wechat.SubscribeMessage{
    ToUser:     openID,
    TemplateID: "TEMPLATE_ID",
    Page:       "pages/order/index?id=o-1",
    Data: map[string]wechat.SubscribeValue{
        "thing1": {Value: "订单已支付"},
        "time2":  {Value: "2026-01-01 12:00"},
    },
})
```

- `AccessToken` 默认缓存 `expires_in - 5m`；token 过期/失效（40001/42001）时发送接口自动
  刷新并重试一次；
- 订阅消息需用户在小程序内授权，模板 ID/字段名必须与公众平台配置一致；
- `page` 不带前导 `/`，可带查询参数；
- 微信 access_token 是应用级全局凭证，多实例部署建议放入 Redis/配置中心共享，
  避免各实例频繁刷新导致互相失效；当前 Client 为进程内缓存；
- 发送失败不要盲目无限重试，按微信错误码处理（如用户未订阅、模板非法）。

## 手机号

```go
phone, err := client.GetPhoneNumber(ctx, phoneCode)
// phone.PhoneNumber / PurePhoneNumber / CountryCode
```

- 手机号 code 一次性，需在有效期内换取；
- 校验 watermark.appid，防止串用其他小程序数据；
- 手机号属于敏感信息，落库前按需加密/脱敏，并记录用户授权。

## 错误处理

```go
var apiErr *wechat.APIError
if errors.As(err, &apiErr) {
    log.Warn("wechat api error", "code", apiErr.Code, "msg", apiErr.Message)
}
```

- `ErrInvalidConfig`：AppID/AppSecret/Endpoint 非法；
- `ErrDecrypt`：session_key/密文/IV/padding/watermark 非法；
- `APIError`：微信 errcode/errmsg；
- 网络/HTTP 错误原样包装，是否重试由业务决定。

## 安全建议

- AppSecret、session_key、access_token 不写日志、不下发客户端；
- 服务端调用微信接口的出口 IP 如需白名单，在公众平台配置；
- 登录态使用框架 JWT/会话，不要直接把 session_key 当作用户 token；
- 订阅消息/手机号接口做限流与幂等，避免用户重复点击造成重复扣费/发送；
- 用户数据解密后仍需鉴权、租户隔离与敏感字段加密（cryptox）。
