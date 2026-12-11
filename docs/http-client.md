# 下游 HTTP Client

`httpx/client` 提供服务间 JSON API 调用，复用标准库 `net/http`，并默认加入
OpenTelemetry Transport。它适合调用内部微服务、支付网关和第三方 REST API。

## 创建客户端

```go
paymentClient, err := client.New("https://payment.example.com/api", client.Options{
    Timeout:         3 * time.Second,
    MaxAttempts:     3,
    InitialBackoff:  100 * time.Millisecond,
    MaxBackoff:      time.Second,
    Headers: http.Header{
        "Authorization": []string{"Bearer " + serviceToken},
    },
})
```

默认超时 10s、最多执行 3 次、退避从 100ms 翻倍至 1s，响应体上限 8 MiB。

默认 Transport 已做基础加固：

- 最大空闲连接 100，单 host 20，空闲回收 90s；
- TLS 握手超时 10s，强制最低 TLS 1.2，启用 HTTP/2；
- 可通过 `TLSConfig`（仍强制 >=1.2）、`MaxIdleConnsPerHost`、`IdleConnTimeout` 调整；
- 默认请求体上限 8 MiB，可通过 `MaxRequestBytes` 调整，超限不会发往网络；
- 重试退避默认加入 ±20% 抖动，`Jitter` 可调整，负数关闭；
- `Transport` 可完全替换底层连接池/代理/TLS；外层 OTel Transport 会自动保留。
Client 可并发复用，建议按下游服务创建一个长期实例，不要为每次请求新建。

需要登录会话时配置标准 `http.CookieJar`，登录响应中的 Cookie 会按域名和路径规则保存并
在后续请求中自动回传：

```go
jar, _ := cookiejar.New(nil)
sessionClient, err := client.New("https://account.example.com", client.Options{
    Jar: jar,
})
```

未设置 Jar 时保持默认无状态行为。Jar 应与下游 Client 生命周期一致，不要在不同租户或
用户之间共享同一 Jar，避免会话串用。Cookie 的 Secure、HttpOnly、Domain、SameSite 等属性
仍由下游服务设置，标准库按规则处理。

需要禁止或限制重定向时设置标准 `CheckRedirect`。例如直接保留 3xx 响应：

```go
c, _ := client.New(baseURL, client.Options{
    CheckRedirect: func(req *http.Request, via []*http.Request) error {
        return http.ErrUseLastResponse
    },
})
```

未设置时使用框架默认的**同源重定向策略**：只允许相同 Scheme + Host 的跳转，最多 10 次；
跨主机/跨 Scheme 跳转会被拒绝，避免 Authorization、Cookie 等敏感 Header 被带到其他域。
这与 net/http 默认策略不同，属于安全默认值。

需要放宽或完全禁止时使用：

```go
c, _ := client.New(baseURL, client.Options{
    MaxRedirects: 3, // 0=默认 10；<0 禁止跟随，3xx 作为 HTTPError 返回
    // 或自定义 CheckRedirect；设置后 MaxRedirects 不再生效
    // CheckRedirect: func(req *http.Request, via []*http.Request) error { ... },
})
```

返回 `http.ErrUseLastResponse` 后，3xx 仍按客户端统一非 2xx 规则生成 HTTPError。
自定义跨域策略时必须校验目标 Scheme/Host，不要向不可信域名转发敏感 Header。

## SSRF 防护

当下游 URL 可能来自用户输入（webhook、回调、抓取）时启用：

```go
c, err := client.New(baseURL, client.Options{
    BlockPrivateNetworks: true,
})
```

也可只允许指定域名（精确或 `*.example.com`）：

```go
c, err := client.New(baseURL, client.Options{
    AllowedHosts: []string{"api.partner.com", "*.trusted.example"},
})
```

启用后默认 Transport 会：

- 解析目标域名并只连接公网地址；
- 拒绝回环、RFC1918 私网、链路本地（含云元数据 169.254.169.254）、CGNAT
  `100.64.0.0/10`、IPv6 ULA/link-local、未指定和组播地址；
- 禁用环境代理，避免代理端重新解析私网地址绕过校验；
- DNS 解析到多个地址时跳过被阻断地址。

限制：

- 只对**默认 Transport** 生效；传入自定义 `Transport` 时必须自行实现同等拨号策略；
- 这是网络层防护，仍应配合 URL scheme/host 白名单、认证和超时；
- 不防御 DNS rebinding 之外的协议层攻击，非 HTTP(S) scheme 已在 `New` 阶段拒绝；
- `OutboundPolicy.Validate` 会拒绝空 host、带 scheme/path、非法通配符等配置；
- `OnBlocked(host, reason)` 可接收拒绝回调（`host_not_allowlisted` / `private_address`），
  用于接入安全事件或审计日志。

## 调用指标

```go
m := metrics.New(cfg.App.Name)
paymentClient, _ := client.New("https://payment.example.com", client.Options{
    Name:    "payment",
    Metrics: m,
})
```

输出：

```text
app_http_client_requests_total{client="payment",method="GET",status="200"} 42
app_http_client_requests_total{client="payment",method="POST",status="503"} 2
app_http_client_duration_seconds_count{client="payment",method="POST"} 44
app_http_client_connections_total{client="payment",state="new"} 2
app_http_client_connections_total{client="payment",state="reused"} 40
app_http_client_phase_duration_seconds_count{client="payment",phase="connect"} 2
app_http_client_phase_duration_seconds_count{client="payment",phase="tls"} 2
app_http_client_response_bytes_count{client="payment"} 44
app_http_client_request_bytes_count{client="payment"} 44
```

- `Name` 为空时使用 baseURL host；
- 每次实际尝试记录一次，重试会产生多条；
- 网络错误状态记为 `error`；
- `phase` 指标覆盖 `dns`、`connect`、`tls` 三段耗时；
- 指标适合下游延迟/错误率告警，不建议把完整 URL 作为标签。

## JSON 请求与响应

```go
type CreatePaymentRequest struct {
    OrderID uint  `json:"order_id"`
    Amount  int64 `json:"amount"`
}
type Payment struct {
    ID     string `json:"id"`
    Status string `json:"status"`
}

var payment Payment
err := paymentClient.Do(ctx, client.Request{
    Method: http.MethodPost,
    Path:   "/payments",
    Query:  url.Values{"notify": []string{"true"}},
    Header: http.Header{"Idempotency-Key": []string{idempotencyKey}},
    Body: CreatePaymentRequest{OrderID: order.ID, Amount: order.Amount},
}, &payment)
```

也提供 `Get`、`Post`、`Put`、`Patch`、`Delete` 便捷方法。2xx 且 result 非 nil 时自动解码 JSON；
204 或空响应体可直接返回。请求体在重试时使用相同字节重新构造，不会受到首次读取影响。
请求 Context 中的 RapidGo Request ID 会自动写入 `X-Request-ID`，业务 Header 优先于默认值。

## 表单与原始内容

`PostForm` 发送 application/x-www-form-urlencoded，并把 2xx 响应按 JSON 解码：

```go
var result map[string]any
err := paymentClient.PostForm(ctx, "/oauth/token", url.Values{
    "grant_type": []string{"client_credentials"},
    "client_id": []string{clientID},
}, &result)
```

表单、XML、文本或自行构造的 multipart 内容可使用 RawBody；DoRaw 返回未经 JSON 解码的
响应字节：

```go
data, err := paymentClient.DoRaw(ctx, client.Request{
    Method: http.MethodPut,
    Path: "/documents/42",
    Header: http.Header{"Content-Type": []string{"application/xml"}},
    RawBody: []byte("<document>content</document>"),
})
```

Body 与 RawBody 互斥。RawBody 未设置 Accept 时默认为 */*，Content-Type 应显式指定。
重试会复制并重放相同字节，响应仍受 MaxResponseBytes 限制。RawBody 会占用对应大小的内存，
大文件上传宜控制文件大小或分片，不要把超大文件一次性读入内存；非 2xx 仍返回 HTTPError。

需要 ETag、Location、RateLimit 等响应元数据时使用 DoRawResponse：

```go
response, err := paymentClient.DoRawResponse(ctx, client.Request{Path: "/payments/42"})
if err == nil {
    etag := response.Header.Get("ETag")
    _ = etag
    _ = response.StatusCode
    _ = response.Body
}
```

RawResponse 包含 2xx StatusCode、Header 和原始 Body，Header 会复制，调用方可安全读取。

## 重试策略

默认仅重试 GET、HEAD、OPTIONS、PUT、DELETE；POST 等请求满足任一条件时才重试：

- 请求带 `Idempotency-Key`。
- 显式设置 `RetryAllMethods=true`（确认下游安全后再使用）。

429 和 5xx、临时连接/读写错误会按退避策略重试，4xx 不重试。响应带合法 `Retry-After`
时优先使用服务端要求的时间。`MaxAttempts=1` 可完全关闭重试。Context 取消会立即
中断请求或退避等待。

重试必须配合下游幂等，尤其是创建订单、扣款等写操作。网络超时时服务器可能已经
完成处理，不能因为没有收到响应就假设操作未执行。

## 错误处理

非 2xx 返回 `*client.HTTPError`，包含 Method、URL、StatusCode、Header 和响应 Body：

```go
var httpErr *client.HTTPError
switch {
case errors.As(err, &httpErr) && httpErr.StatusCode == http.StatusNotFound:
    return errorsx.New(errorsx.CodeNotFound, "payment not found")
case errors.As(err, &httpErr) && httpErr.StatusCode >= 500:
    return errorsx.Wrap(err, errorsx.CodeUnavailable, "payment service unavailable")
case err != nil:
    return errorsx.Wrap(err, errorsx.CodeUnavailable, "call payment service failed")
}
```

`HTTPError.Error()` 只输出最多 1 KiB 的响应摘要；完整 Body 仍保留在结构体中。
日志中可能包含下游错误内容，接入方应避免让下游在响应体中返回敏感信息。
