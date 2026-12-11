# SMTP 邮件通知

`mailer.SMTP` 使用 Go 标准库发送邮件，适用于注册验证、密码重置、邀请和系统告警。
`mailer.Sender` 接口也便于在测试中替换为内存实现，或接入第三方邮件 API。

## 配置发送器

```go
sender, err := mailer.NewSMTP(mailer.SMTPConfig{
    Host:     "smtp.example.com",
    Port:     587,
    Username: os.Getenv("SMTP_USERNAME"),
    Password: os.Getenv("SMTP_PASSWORD"),
    From:     "MyApp <noreply@example.com>",
    TLSMode:  mailer.TLSStartTLS,
    Timeout:  10 * time.Second,
})
```

支持三种 TLS 模式：

- `TLSStartTLS`：默认，通常使用 587 端口，先建立 SMTP 连接再升级 TLS。
- `TLSImplicit`：通常使用 465 端口，连接建立后立即 TLS 握手。
- `TLSNone`：不加密，只用于本机开发 SMTP 服务；公网生产环境禁止使用。

Username 为空时跳过 AUTH。`TLSConfig` 可配置私有 CA、ServerName 等；不要在生产环境
设置 `InsecureSkipVerify`。每次 Send 使用独立连接，适合中低频通知，不需要额外关闭生命周期。

## 发送文本和 HTML

```go
err := sender.Send(ctx, mailer.Message{
    To:      []string{"Alice <alice@example.com>"},
    Cc:      []string{"audit@example.com"},
    Bcc:     []string{"archive@example.com"},
    Subject: "验证你的账号",
    Text:    fmt.Sprintf("验证码：%s，10 分钟内有效。", code),
    HTML:    fmt.Sprintf("<p>验证码：<strong>%s</strong></p>", template.HTMLEscapeString(code)),
})
```

同时提供 Text 和 HTML 时生成 `multipart/alternative`，只提供一种时生成对应单正文邮件。
中文 Subject 使用 MIME 编码，正文使用 quoted-printable。重复信封收件人会被去重。
Message.From 可覆盖默认 From。

Bcc 只参与 SMTP RCPT，不会写入邮件头。Subject 和地址中的换行会被拒绝，防止 Header
注入。至少需要一位收件人，以及非空 Text 或 HTML。

## Reply-To、Message-ID 与自定义 Header

客服回复、退信处理和退订链接可使用扩展字段：

```go
err := sender.Send(ctx, mailer.Message{
    To:       []string{"alice@example.com"},
    ReplyTo:  "Support <support@example.com>",
    MessageID: "message-42@example.com",
    Subject:  "Hello",
    Text:     "body",
    Headers: map[string]string{
        "List-Unsubscribe": "<https://example.com/unsubscribe>",
        "X-Priority": "1",
    },
})
```

Reply-To 只写入邮件头，不会加入 SMTP 信封收件人。MessageID 可写 id@domain 或完整
`<id@domain>`，缺少一侧括号、空白或换行会被拒绝。自定义 Header 按名称排序输出，字段名
仅允许字母、数字和连字符，值禁止 CR/LF/NUL；From、To、Subject、Content-Type 等标准字段
以及大小写不同的重复字段不能通过 Headers 覆盖。

## 异步与重试

SMTP 网络错误会直接返回。Send 自带 10 秒默认超时，Context 取消会中断连接、TLS
握手和读写。验证码、订单通知等业务邮件建议先通过 Outbox 写入消息，再由消费者发送，
使用 `mq.NewRetryHandler` 做有限重试，避免 SMTP 短暂故障阻塞用户请求。

```go
func consumeEmail(ctx context.Context, msg mq.Message) error {
    var message mailer.Message
    if err := json.Unmarshal(msg.Value, &message); err != nil {
        return mq.MarkPermanent(err)
    }
    return sender.Send(ctx, message)
}
```

邮件是否被服务商最终投递不能仅由 SMTP 250 确认，关键通知应结合服务商 webhook、
退信处理和业务状态查询。当前内置消息覆盖文本/HTML，附件、模板渲染和邮件服务商
API 可通过 `mailer.Sender` 扩展。

## 邮件附件

Message.Attachments 支持报表、账单等文件，正文与附件通过 multipart/mixed 发送：

```go
err := sender.Send(ctx, mailer.Message{
    To:      []string{"finance@example.com"},
    Subject: "Monthly report",
    Text:    "Attached is the monthly report.",
    Attachments: []mailer.Attachment{{
        Filename:    "report.csv",
        ContentType: "text/csv",
        Data:        reportBytes,
    }},
})
```

附件使用 Base64 编码，ContentType 为空时为 application/octet-stream。Filename 仅用于
显示，不能包含路径、NUL 或换行；Content-Type 也拒绝换行，防止 Header 注入。
Text/HTML 正文仍至少需要一个，便于不支持附件的客户端理解邮件内容。

附件会全部读入内存并参与 MIME 构建，大文件应控制业务大小或使用 storage.URLSigner
发送限时下载链接，避免 SMTP 阻塞和邮件服务商退信。公网附件需经过与上传相同的内容
安全审核，不发送可执行文件或未经检查的用户文件。

## SMTP 就绪探活

`SMTP.HealthCheck(ctx)` 可直接注册到 readiness：

```go
healthReg.Register("smtp", sender)
```

探活复用实际发送的 TLS、STARTTLS 和认证连接逻辑，完成 SMTP 问候与 QUIT 后立即返回，
不会发送 MAIL FROM、RCPT TO 或邮件正文。连接失败、TLS 握手失败或认证失败会使实例
就绪检查失败，便于提前发现邮件基础设施异常。

## 邮件模板渲染

`mailer.Renderer` 用 `text/template` 渲染主题/纯文本、用 `html/template` 渲染 HTML 正文，
HTML 中的用户数据会自动转义：

```go
renderer, err := mailer.NewRenderer(
    "欢迎 {{.Name}}",
    "你好 {{.Name}}，验证码：{{.Code}}",
    "<p>你好 {{.Name}}</p><p>验证码：<b>{{.Code}}</b></p>",
    map[string]any{"upper": strings.ToUpper},
)
if err != nil {
    log.Fatal(err)
}

rendered, err := renderer.Render(map[string]string{
    "Name": "Alice",
    "Code": "1234",
})
// rendered.Subject / Text / HTML

// 或保留收件人/附件/Header，只替换主题与正文
message, err := renderer.RenderMessage(mailer.Message{
    To: []string{"alice@example.com"},
}, data)
err = sender.Send(ctx, message)

// 一步渲染并发送
err = renderer.Send(ctx, sender, mailer.Message{To: []string{"alice@example.com"}}, data)
```

从文件加载：

```go
renderer, err := mailer.NewRendererFromDir("templates/mail",
    "welcome.subject.tmpl",
    "welcome.txt.tmpl",
    "welcome.html.tmpl",
    nil,
)
```

- 主题模板必填，文本/HTML 至少一个；空文本或 HTML 路径表示不启用该格式；
- 模板缺少 map 键会返回错误（`missingkey=error`），避免发出 `map has no entry` 占位；
- 自定义函数通过 `Funcs` 传入，函数映射会在创建时复制；
- HTML 模板自动转义 `<script>` 等不可信内容；如确需输出受信任 HTML，使用
  `template.HTML` 并确保来源完全可信；
- 主题渲染结果若包含换行，`Send` 会在邮件头校验阶段拒绝，防止 Header 注入；
- 模板渲染是纯内存操作，Renderer 可并发复用；模板源文件属于可信代码，不要从用户输入加载。

## HTTP 邮件服务商

除 SMTP 外，`mailer` 还内置 SendGrid v3 与 Mailgun HTTP 发送器，均实现
`mailer.Sender`，可直接替换：

```go
var sender mailer.Sender

sender, err = mailer.NewSendGrid(mailer.SendGridConfig{
    APIKey:   os.Getenv("SENDGRID_API_KEY"),
    From:     "Shop <shop@example.com>",
    MaxRetries: 1,
})
// 或
sender, err = mailer.NewMailgun(mailer.MailgunConfig{
    Domain:   "mg.example.com",
    APIKey:   os.Getenv("MAILGUN_API_KEY"),
    From:     "Shop <shop@example.com>",
    MaxRetries: 1,
})

err = sender.Send(ctx, mailer.Message{
    To:      []string{"alice@example.com"},
    Subject: "订单已支付",
    Text:    "订单已支付。",
    HTML:    "<p>订单已支付。</p>",
})
```

- `From` 为默认发件人，`Message.From` 可覆盖；发件域需在服务商完成验证；
- 文本/HTML/抄送/密送/Reply-To/自定义 Header/附件与 SMTP 使用同一 `Message`；
- SendGrid 使用 Bearer API Key；Mailgun 使用 `api` + API Key Basic Auth；
- 附件以 Base64（SendGrid）或 multipart（Mailgun）传输；
- 429/5xx/网络错误可按 `MaxRetries` 指数退避重试；4xx 不重试；
- HTTP 错误返回 `*mailer.HTTPError`，包含 Provider、Status、响应体摘要；
- 服务商 API 成功仅代表已接收，最终投递仍需 webhook/退信处理；
- 不要把 API Key 写入代码或日志，使用密钥管理/环境变量。

SendGrid 默认端点 `https://api.sendgrid.com/v3/mail/send`，Mailgun 默认
`https://api.mailgun.net`，可通过 `Endpoint` 指向代理或测试服务。

### 指标

```go
sender, _ := mailer.NewSendGrid(mailer.SendGridConfig{
    APIKey:  key,
    From:    from,
    Metrics: metrics.New(cfg.App.Name),
})
```

```text
app_mail_deliveries_total{provider="sendgrid",result="ok"} 100
app_mail_deliveries_total{provider="mailgun",result="error"} 1
app_mail_duration_seconds_count{provider="sendgrid"} 101
app_mail_errors_total{provider="sendgrid",reason="http_5xx"} 1
```

原因：`http_4xx`、`http_5xx`、`rate_limited`、`timeout`、`canceled`、`transport`。

## 端点 SSRF 防护

`SendGridConfig` / `MailgunConfig` 支持：

```go
mailer.SendGridConfig{
    APIKey:               key,
    Endpoint:             endpoint,
    BlockPrivateNetworks: true,
    AllowedHosts:         []string{"api.sendgrid.com", "*.mail.example"},
}
```

- `BlockPrivateNetworks` 拒绝回环/私网/链路本地/CGNAT 地址；
- `AllowedHosts` 精确或通配限制目标域名，并在构造时校验 Endpoint；
- `OnBlocked(host, reason)` 可接入安全审计；
- 任一网络策略启用时不能同时传自定义 `HTTPClient`；
- 内部邮件代理访问私网时保持关闭并使用域名/网络白名单。

