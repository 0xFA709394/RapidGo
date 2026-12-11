# 聊天 / 告警通知

`notify` 提供常用 IM/告警 Webhook 发送器：Slack、Telegram、Discord、企业微信、钉钉。
适合部署通知、告警、运营提醒；与 `sms`/`mailer`/`push` 互补。

## 消息模型

```go
type Message struct {
    Title    string // 部分渠道标题（钉钉 markdown）
    Text     string // 纯文本
    Markdown string // Markdown；非空时优先使用
}
```

发送器实现统一 `Sender`：

```go
type Sender interface {
    Send(ctx context.Context, message Message) error
}
```

## Slack

```go
sender, err := notify.NewSlack(notify.SlackConfig{
    WebhookURL: os.Getenv("SLACK_WEBHOOK_URL"),
    MaxRetries: 2,
})
err = sender.Send(ctx, notify.Message{Markdown: "订单 *o-1* 支付失败"})
```

## Telegram

```go
sender, err := notify.NewTelegram(notify.TelegramConfig{
    BotToken: os.Getenv("TELEGRAM_BOT_TOKEN"),
    ChatID:   os.Getenv("TELEGRAM_CHAT_ID"),
    // Endpoint 默认 https://api.telegram.org
})
```

- Markdown 非空时使用 `parse_mode=Markdown`；
- 单条上限 4096 字符，超长返回错误（需自行拆分）。

## Discord

```go
sender, err := notify.NewDiscord(notify.DiscordConfig{
    WebhookURL: os.Getenv("DISCORD_WEBHOOK_URL"),
})
```

单条上限 2000 字符。

## 企业微信机器人

```go
sender, err := notify.NewWeCom(notify.WeComConfig{
    WebhookURL: os.Getenv("WECOM_WEBHOOK_URL"),
})
sender.Send(ctx, notify.Message{Markdown: "**构建成功**\n> 版本 v1.2.3"})
```

Markdown 非空时使用 `msgtype=markdown`，否则 `text`；上限 4096 字符。

## 钉钉机器人

```go
sender, err := notify.NewDingTalk(notify.DingTalkConfig{
    WebhookURL: os.Getenv("DINGTALK_WEBHOOK_URL"),
    Secret:     os.Getenv("DINGTALK_SECRET"), // 可选加签
    MaxRetries: 2,
})
sender.Send(ctx, notify.Message{Title: "告警", Markdown: "### CPU 95%\n请立即处理"})
```

- Secret 非空时自动追加 `timestamp` 与 `sign`（HMAC-SHA256 + Base64）；
- Markdown 使用 `msgtype=markdown`，标题默认“通知”；否则 `text`；
- 上限 20000 字符。

## 重试与错误

- 所有发送器支持 `Timeout`、`HTTPClient`、`MaxRetries`、`RetryBackoff`；
- `BlockPrivateNetworks` 可禁止默认客户端访问回环/私网/链路本地/CGNAT 地址；
- `AllowedHosts` 可限制目标域名（精确或 `*.example.com`）；两者都不能与自定义
  `HTTPClient` 同时使用；
- `OnBlocked(host, reason)` 可接收拒绝回调，接入安全审计；
- 429/5xx/网络错误按指数退避重试，4xx 不重试；
- 响应含 `Retry-After` 时优先遵循（上限 5s）；
- HTTP 错误返回 `*notify.HTTPError`（Provider/Status/Body）；
- 上下文取消立即停止等待。

```go
var httpErr *notify.HTTPError
if errors.As(err, &httpErr) {
    log.Warn("notify failed", "provider", httpErr.Provider, "status", httpErr.Status)
}
```

## 指标

```go
sender, _ := notify.NewSlack(notify.SlackConfig{
    WebhookURL: url,
    Metrics:    metrics.New(cfg.App.Name),
})
```

```text
app_notify_deliveries_total{provider="slack",result="ok"} 100
app_notify_deliveries_total{provider="slack",result="error"} 1
app_notify_duration_seconds_count{provider="slack"} 101
```

provider 取值：`slack`、`telegram`、`discord`、`wecom`、`dingtalk`。

失败原因：

```text
app_notify_errors_total{provider="slack",reason="http_5xx"} 1
app_notify_errors_total{provider="slack",reason="rate_limited"} 0
```

原因：`http_4xx`、`http_5xx`、`rate_limited`、`timeout`、`canceled`、`transport`。

## SSRF 防护

如果通知 URL（例如租户自定义 Slack/企业微信 webhook）可能来自用户输入：

```go
sender, err := notify.NewSlack(notify.SlackConfig{
    WebhookURL:           userProvidedURL,
    BlockPrivateNetworks: true,
})
```

启用后默认 HTTP 客户端会拒绝回环、RFC1918、链路本地（含云元数据）、CGNAT、
IPv6 ULA 和组播地址，并禁用环境代理。该选项不能与自定义 `HTTPClient` 同时使用；
自定义 Transport 时必须自行实现同等拨号策略。

## 安全与使用建议

- Webhook URL/Token 属于凭证，放密钥管理，不写日志/仓库；
- 对告警做限流/去重/聚合，避免故障时通知风暴；
- 发送失败不应阻塞主业务，建议经 Worker/Outbox 异步发送；
- Slack/Telegram/Discord/企业微信/钉钉的 Markdown 语法不完全一致，复杂排版需按渠道适配；
- 通知内容可能包含业务数据，先脱敏；不要把用户隐私/密钥发到群聊；
- 关键告警同时配置值班升级与短信/电话兜底。
