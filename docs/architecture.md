# 架构总览

## 分层

```
┌────────────────────────── 业务工程（rapidgo new 生成）──────────────────────────┐
│  cmd/server        组件装配（唯一入口，全部显式可读）                            │
│  internal/
│    handler         HTTP 处理器（gen crud 生成点）                                │
│    model           GORM 模型（gen crud 生成点）                                  │
│    router          路由 + 中间件链装配                                            │
│    job / consumer  cron 任务 / MQ 消费者                                          │
│    grpcsvc         gRPC 业务服务实现（examples/grpc 注入）                         │
│    pb              buf generate 生成的 proto 代码                                  │
│  api/              proto 源文件（buf.gen.yaml 同级）                               │
│  configs/          YAML 配置（RAPIDGO_* 环境变量覆盖）                             │
└──────────────────────────────────────────────────────────────────────────────┘
                     │ 依赖（replace 本地联调 → 发布后指向版本号）
┌────────────────────────── 框架库 github.com/rapidgo/rapidgo ─────────────────┐
│  rapidgo           App 生命周期 / Component / FuncComponent                     │
│  config            默认值 → YAML → 环境变量 / Dynamic 文件热更新 / Remote HTTP      │
│  admin             受保护管理端点：cron 手动执行 / worker 统计 / 聚合健康检查        │
│  diagnostics       受保护 pprof / expvar / 构建与运行时信息                        │
│  audit             GORM 审计存储 / 异步批量 Sink / 条件查询                        │
│  quota             小时/天/月用量配额：Redis 原子扣减 / 内存 / HTTP 中间件           │
│  ratelimit         内置令牌桶：HTTP / gRPC / IM 限流                                │
│  redisx            内置 RESP2 Redis 客户端（ZSet/事务/Streams；默认，go-redis 可选）      │
│  internal/crypto   内置 bcrypt/Blowfish 与 HKDF（已替代 x/crypto 直接依赖）           │
│  internal/yaml     内置 YAML 解析（已替代 gopkg.in/yaml.v3）                         │
│  logx              slog：console/json、文件轮转、组件级、请求上下文、字段脱敏      │
│  i18n              YAML 文案 / Accept-Language / 回退 / 请求级翻译                 │
│  errorsx           业务错误码 → HTTP status / gRPC code 映射                     │
│  auth              JWT·JTI 撤销 / API Key / RBAC / bcrypt / 安全令牌              │
│  jwt               内置 JWT：HS256/384/512 / Claims / kid / iss·aud·leeway             │
│  validator         内置标签校验：required/min/max/dive/自定义规则                   │
│  oauth2            OAuth 2.0 授权码 + PKCE / state / token 刷新 / userinfo          │
│  captcha           图形验证码：PNG 渲染 / 一次性校验 / memory·Redis 存储           │
│  featureflag       特性开关 / 百分比灰度 / 白黑名单 / 文件热加载                    │
│  idgen             Snowflake / ULID / 加密随机短 ID                               │
│  search            搜索抽象 / 内存倒排索引 / 中英文分词 / BM25 / 过滤分页          │
│  imagex            图片解码限制 / 双线性缩放 / 缩略图 / 裁剪 / 编码                │
│  cryptox           AES-256-GCM / AAD / 版本化密文 / 密钥轮换                       │
│  tenancy           租户上下文 / GORM 自动隔离 / 系统上下文 / HTTP 注入              │
│  push              推送抽象 / FCM HTTP v1 / APNs HTTP-2 / token 缓存与重试          │
│  webpush           Web Push：VAPID JWT / aes128gcm / 浏览器通知                    │
│  wechatpay         微信支付 v3：签名 / 下单 / 查询 / 通知验签解密                  │
│  alipay            支付宝 RSA2：下单 / 查询 / 退款 / 响应与通知验签                │
│  httpx             net/http 路由 / Ctx / 统一响应 / Bind / 上传 / SSE / CSV       │
│  openapi           OpenAPI 3.0 文档生成 / Swagger UI                              │
│  httpx/client      下游 JSON Client：超时 / 幂等重试 / RequestID / OTel           │
│  circuitbreaker    三态熔断：代际凭证 / 失败阈值 / 半开探测 / 并发上限           │
│  bulkhead          舱壁隔离：并发上限 / 有界等待 / 取消 / Server·Client 接入       │
│  httpx/middleware  recovery·requestid·accesslog·cors·timeout·ratelimit·jwt·     │
│                    securityheaders·metrics·audit·gzip·etag·deprecation          │
│  orm               GORM：多驱动 / 慢查询 / Tx / Repo / 迁移 / 读写分离             │
│  cache             Redis / 分布式锁 / Cache-Aside / 泛型回源合并                  │
│  idempotency       HTTP 幂等：原子领取 / 并发合并 / 响应重放 / memory·Redis       │
│  storage           对象存储接口 / 本地原子写入 / 安全 key / 流式读取               │
│  uploads           分片上传 / 断点续传 / 校验合并 / 过期清理                        │
│  signature         开放 API HMAC 请求签名 / 时间戳 / nonce 防重放                  │
│  storage/s3        S3·MinIO·OSS / SigV4 / 预签名 / Multipart / 列表                │
│  xlsx              Excel 读写：Workbook/Sheet / 样式 / 共享字符串 / 资源限制         │
│  pdf               PDF 生成：内置 TrueType / 图片 / 表格 / 分页 / 线条矩形           │
│  mailer            SMTP：文本·HTML / CC·BCC / STARTTLS·隐式 TLS / Context          │
│  sms               短信：阿里云 / 腾讯云 / Webhook / 内存 / E.164 规范化·脱敏       │
│  notify            聊天告警：Slack / Telegram / Discord / 企业微信 / 钉钉           │
│  webhook           Webhook：HMAC-SHA256 / 时间戳窗口 / Body 恢复 / 出站签名投递     │
│  cronx             内置 cron 解析/调度 / recover / 防重入 / 锁                      │
│  worker            本地后台任务：固定并发 / 有界背压 / 重试 / 停机排空             │
│  grpcx             gRPC Server/Client / HTTP→gRPC JSON Gateway                    │
│  wsx               WebSocket：连接注册 / 房间 / 心跳 / 广播 / 连接上限            │
│  websocket         内置 RFC 6455：升级 / 帧 / 掩码 / ping-pong / 客户端            │
│  mq                Bus：memory / kafka / Redis Streams / 重试 / 死信 / 幂等      │
│  outbox            事务型发件箱：同事务写入 / 租约领取 / 重试 / 至少一次投递       │
│  inbox             事务型收件箱：唯一事件记录 / 业务与去重同事务提交               │
│  im                IM：协议 / 私聊 / 历史 / presence / 跨节点扇出 / 管理端点      │
│  metrics / health / tracing   内置指标 / 探活聚合 / OTel                           │
└──────────────────────────────────────────────────────────────────────────────┘
```

## 组件生命周期

所有组件实现 `rapidgo.Component`（`Name/Start/Stop`）：

1. `Start` 按注册顺序执行，必须**非阻塞**（监听/连接就绪后立即返回）。
   HTTP 组件在 Start 内**同步建立监听**——端口冲突在启动阶段直接报错。
2. 全部就绪后 App 输出启动横幅（版本、环境、组件清单）。
3. 收到 SIGINT/SIGTERM 或外部 ctx 取消 → **逆序 Stop**，超时由
   `WithShutdownTimeout` 控制（默认 10s）。HTTP Server 同时遵守传入 Context 与
   `http.shutdown_timeout`，取较早截止时间，慢请求不会绕过 App 的停机窗口；可选
   `http.drain_delay` 在 readiness 摘流后、关闭监听前等待负载均衡完成摘除。
   gRPC 先把 health 状态切换为 NOT_SERVING 通知负载均衡摘流，再执行 GracefulStop，
   超时强制 Stop 并返回 Context 错误，不再把强制停机误报为成功。
4. 任一组件启动失败 → 回滚已启动组件（逆序 Stop）并返回错误。启动错误与回滚清理
   错误通过 errors.Join 同时保留，可分别用 errors.Is/As 检查；停机时某个组件失败
   不会中断其他组件清理，Shutdown 汇总全部带组件名的错误。

`rapidgo.NewFuncComponent(name, start, stop)` 用于无状态启停逻辑
（如 tracing shutdown）。生产环境（`app.env=prod`）在 New 时执行严格
配置校验，安全项缺失直接拒绝启动。

## 请求链路（HTTP）

```
Recovery → RequestID(校验/生成 req_id + logger) → AccessLog(client_ip)
→ CORS → SecurityHeaders → Timeout(首写生效语义)
→ 路由(ServeMux 增强) → Metrics(路由模板标签) → 业务 Handler
```

- Handler 签名 `func(*httpx.Ctx) error`：返回 error 即按统一格式响应
  （4xx WARN / 5xx ERROR 自动落日志）；Ctx 提供 JSON、Created/Accepted/NoContent、分页、
  重定向、下载、Stream、CSV 和 SSE 助手。
- 未匹配请求同样经过全局中间件（404 也带 req_id 与 access log）。
- WebSocket 端点经 `HandleRaw` 挂载，中间件包装器转发 `http.Hijacker`，
  Hijack 后超时兜底自动让位。

## 跨节点拓扑（IM / MQ）

- **MQ**：kafka 消费组横向扩容（同 group 分摊）；memory 总线为进程内广播
  （开发/单机）。生产者 writer 按 topic 复用，App 停机统一关闭。
- **IM**：房间消息与私聊均经总线主题 `im.fanout` 扇出——kafka 下各节点
  无消费组独立位点（广播语义、从最新开始），按 nodeID 去重；房间消息投递
  本地房间成员，私聊按 `To` 在持有该用户连接的节点投递。

## 设计约定

- **默认可运行**：sqlite + memory 总线，零外部依赖即可 `go run`；
  mysql/redis/kafka 通过配置切换，不上则不装配。
- **显式装配**：main.go 里所有组件一屏可见，没有隐藏的全局注册。
- **错误即值**：`errorsx.Error{Code,Msg}` 贯穿 HTTP/gRPC/日志三层映射，
  业务代码只关心业务码。CodeUnavailable 对应 503/Unavailable，CodeTimeout 对应
  504/DeadlineExceeded；context.DeadlineExceeded 自动归一为 CodeTimeout 并保留错误链。
  errorsx.From 使用标准 errors.As，支持 errors.Join 的多错误解包。
