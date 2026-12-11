# Changelog

## Unreleased

### 修复
- **静态文件符号链接逃逸防护**：使用 `os.Root` 限制在静态目录内。
- **静态文件 HEAD 支持**：GET/HEAD 均可访问。
- **静态文件隐藏文件防护**：拒绝 `.env` 等点文件。
- **静态文件目录列表**：`HandleFileServer` 禁止目录列表，仅允许 index.html。
- **IM 跨节点 presence 测试竞态**：先等待 alice 进房确认，再让 bob join；连续 10 次全量通过。
### 新增
- **验证与质量门禁文档**：make verify 覆盖范围与扩展测试。
- **README/清单加入 `make verify` 门禁**。
- **指标名/标签名构造校验**：非法名称在注册时 panic。
- **`make verify` 全量门禁**：build/vet/test/race/demo 编译。
- **doctor 检查静态缓存头注入**。
- **静态文件 Cache-Control**：`HandleFileServerWithCache` 与 `http.static_cache_control`。
- **文档锚点测试**：校验 README/docs 内部 `#fragment` 链接。
- **doctor 提示 max_header_bytes 默认值**。
- **doctor 提示 access_log_trust_proxy 风险**。
- **doctor 提示生产未启用 access_log**。
- **生产检查清单加入 doctor 步骤**。
- **doctor 拒绝常见弱 JWT secret**。
- **doctor 提示生产 gRPC reflection**。
- **doctor 检查 max_conns 与日志目录**。
- **doctor 提示静态目录缺失**。
- **doctor 检查 HTTP/gRPC 监听地址**。
- **doctor 检查 Cron 时区**。
- **doctor 提示 insecure_skip_verify**：生产 Redis/Kafka TLS 中间人风险。
- **Dashboard 结构测试**：面板标题唯一、targets/gridPos/datasource 完整。
- **告警规则结构测试**：分组/表达式/severity/annotations/括号平衡。
- **脚手架可观测性一致性测试**：dashboard 面板数与告警规则结构。
- **Markdown 链接测试**：校验 README/docs 内部相对链接。
- **README 生产就绪与可观测性概览**。
- **指标基准测试**：记录与抓取性能基线。
- **doctor 提示生产默认 issuer/auto_migrate**。
- **自定义指标重复注册保护**：同名自定义指标 panic。
- **doctor 提示指标 namespace 规范化**。
- **doctor 提示生产本地驱动**：sqlite / memory 总线。
- **doctor 检查 MQ 重试/并发配置**。
- **doctor 检查 DB/Redis 容量与慢阈值**。
- **doctor 检查 HTTP 超时/停机配置**。
- **doctor 检查 JWT TTL**：过长/过短告警。
- **doctor 明文凭据告警**：Redis/Kafka SASL 未启用 TLS。
- **doctor 检查 CA 有效期**：过期报错，30 天内过期告警。
- **doctor 检查证书有效期**：过期/未生效报错，30 天内过期告警。
- **doctor 解析 TLS 证书/CA**：提前发现无效 PEM/证书私钥不匹配。
- **doctor 检查 TLS 文件存在性**。
- **业务指标埋点文档**：注册、写入、PromQL 与基数建议。
- **自定义 HistogramVec**：带标签业务直方图。
- **自定义 Histogram**：`RegisterHistogram`。
- **业务自定义指标**：`RegisterCounter`/`RegisterGauge`/`RegisterCounterVec`。
- **TLS/mTLS 轮换文档**：服务端证书、客户端 CA、零停机顺序与回滚。
- **客户端 CA 7 天 page 告警**。
- **客户端 CA 过期指标/告警/面板**：mTLS CA 热更新后刷新。
- **doctor JSON 输出**：`--format json` 便于 CI。
- **脚手架 doctor 集成测试**：生成配置通过 error 级生产检查。
- **doctor TLS 检查扩展**：HTTP/gRPC/Redis/Kafka 证书配对与 mTLS CA。
- **`rapidgo doctor`**：检查生产配置风险（TLS/JWT/CORS/DB/MQ/限制）。
- **生产上线检查清单**：配置/TLS/认证/限流/数据/存储/可观测性/演练。
- **嵌套配置环境变量**：支持 `RAPIDGO_HTTP_TLS_*`、`RAPIDGO_MQ_KAFKA_SASL_*` 等。
- **健康缓存失效**：注册新依赖时清空 readiness 缓存。
- **CORS 通配符修复**：`AllowOrigins: ["*"]` 正确反射 Origin。
- **TLS 热更新回调测试**：验证证书过期时间随热更新刷新。
- **TLS 证书热更新**：HTTP/gRPC 通过内部 `tlsutil` 在证书/私钥 mtime 变化后
  新握手自动加载，失败保留旧证书，支持零停机轮换。
- **Retry-After 支持**：Webhook、通知渠道与短信网关在 429/5xx 时优先遵循
  `Retry-After`（秒/HTTP-date，上限 5s），避免持续冲击下游。
- **HTTP 客户端传输层加固**：默认连接池、90s 空闲回收、10s TLS 握手、
  最低 TLS 1.2、HTTP/2，并支持 TLSConfig/连接池参数覆盖。
- **邮件 HTTP 端点 SSRF 防护**：SendGrid/Mailgun 支持 `BlockPrivateNetworks` 与
  `AllowedHosts`，复用安全 Transport，禁止自定义客户端绕过策略。
- **安全事件响应 Runbook**：新增 `docs/security-runbook.md`，覆盖密钥/凭据泄漏、
  会话撤销、Redis/Kafka 入侵、证书轮换、DDoS、数据外泄与保留策略。
- **Redis/Kafka 客户端证书热更新**：复用 `tlsutil`，客户端证书文件变化后
  新连接自动加载，CA 变更仍需重启。
- **安全事件 CSV 导出**：`securityevents.GormStore.ExportCSV` 支持过滤/分批导出，
  便于表格分析。
- **出站拦截回调扩展**：Notify/SMS/Web Push/Mailer 均支持 `OnBlocked`，
  统一接入安全事件与审计。
- **出站拦截回调**：`httpx/client` 与 Webhook 支持 `OnBlocked(host, reason)`，
  可将 SSRF/白名单拒绝接入安全审计。
- **安全事件导出**：`securityevents.GormStore.ExportNDJSON` 按过滤条件分批导出
  NDJSON，适合取证与离线分析。
- **安全事件查询**：`securityevents.GormStore.List` 支持 reason/user/tenant/status/
  path/request_id/时间范围过滤与分页。
- **下游连接阶段指标**：新增 `http_client_phase_duration_seconds{client,phase}`，
  覆盖 DNS/Connect/TLS 握手耗时。
- **Kafka TLS/SASL**：新增 `mq.kafka.tls` 与 `mq.kafka.sasl`（当前 PLAIN），
  统一作用于 writer/reader/metadata 健康检查。
- **Redis TLS/mTLS**：`redis.tls` 支持 CA、客户端证书、ServerName、最低 TLS 1.2/1.3，
  内置 redisx 与 go-redis 驱动均生效。
- **下游连接复用指标**：`http_client_connections_total{client,state}` 区分
  `new`/`reused`，用于评估连接池和 keep-alive 效果。
- **告警规则示例**：新增 `deploy/alert-rules.yml` 与
  `docs/alerting.md`，覆盖 HTTP/gRPC、安全事件、MQ、下游调用、归档与运行时。
- **归档任务指标**：审计/安全事件维护任务支持 `Metrics`，输出运行结果、
  归档数量和最后成功时间。
- **安全事件自动维护任务**：`securityevents.Maintenance` 按保留期定期归档过期事件，
  支持手动 Run、组件生命周期与失败重试。
- **审计自动维护任务**：新增 `audit.Maintenance`，按保留期周期性归档过期审计
  记录，支持手动 Run 与组件生命周期。
- **通用对象校验和**：`storage.VerifyChecksum` / `VerifyChecksums` 支持任意
  `storage.Store` 的 SHA-256 sidecar 校验，审计与安全事件归档复用。
- **安全事件归档**：`securityevents.GormStore.Archive` 将过期事件写成带
  `.sha256` 的 NDJSON 后分批删除。
- **安全事件保留清理**：`securityevents.GormStore.PurgeBefore` 分批删除过期事件。
- **安全事件 GORM 存储**：新增 `securityevents.GormStore` 与
  `rapidgo_security_events` 表，可直接接入异步 Sink。
- **批量归档校验**：`audit.VerifyArchives` 按前缀分页校验全部 NDJSON 与 sidecar。
- **归档校验**：新增 `audit.VerifyArchive`，流式校验 NDJSON 与 `.sha256` sidecar。
- **Redis Streams 积压查询**：`RedisBus.Backlog` 支持 group pending / stream 长度，
  便于接入健康检查和运维指标。
- **审计归档校验**：每批 NDJSON 归档同时写 `.sha256` sidecar，校验和写入失败
  不会删除源记录。
- **HTTP Client 请求上限与退避抖动**：默认 8 MiB 请求体上限、重试 ±20% 抖动，
  支持 `MaxRequestBytes` / `Jitter` 调整。
- **审计归档**：`audit.GormStore.Archive` 将过期记录批量写成 NDJSON 到
  `storage.Store`，成功后再删除数据库记录，支持本地/S3 等对象存储。
- **审计保留清理**：`audit.GormStore.PurgeBefore` 按时间分批删除过期记录，
  避免大事务锁表，可接入 cron。
- **出站域名白名单**：`httpx/client`、Webhook、通知渠道、短信网关和 Web Push
  支持 `AllowedHosts`（精确/通配域名），限制下游目标。
- **下游 HTTP 调用指标**：`httpx/client` 支持 `Name`/`Metrics`，输出
  `http_client_requests_total{client,method,status}` 与延迟直方图。
- **MQ 积压指标**：内存总线新增 `mq_subscriber_queue_depth{topic}`，通过
  `MemoryBus.WithMetrics` 接入。
- **MQ 消费指标**：新增 `mq_messages_total{result,topic}` 与
  `mq_handler_duration_seconds`，`Consumer.WithMetrics` 接入。
- **MQ 消费者健康检查**：`mq.Consumer` 实现 `health.Checker`，未启动/已停止/停机中
  返回失败，并透传底层 Bus 探活，可接入 `/readyz`。
- **安全事件指标**：`metrics.Metrics` 新增 `security_events_total{protocol,reason}`；
  HTTP 安全事件中间件与 gRPC 安全事件拦截器可直接计数。
- **安全事件异步 Sink**：新增 `securityevents.Sink`，队列+批量+重试+生命周期，
  避免安全拒绝路径阻塞数据库/消息队列。
- **Web Push SSRF 防护**：`webpush.Config.BlockPrivateNetworks` 拒绝用户订阅
  端点指向内网地址，复用安全 Transport；与自定义 HTTPClient 互斥。
- **gRPC 安全事件**：新增 `WithSecurityEventSink`、unary/stream 安全事件拦截器与
  `SecurityLog`，记录 Unauthenticated/PermissionDenied/ResourceExhausted。
- **短信 Webhook SSRF 防护**：`sms.WebhookConfig.BlockPrivateNetworks` 复用安全
  Transport，禁止用户可控短信网关访问内网地址；与自定义 Client 互斥。
- **MQ 消费/重试统一配置**：新增 `consumer_concurrency`、`retry_max_attempts`、
  `retry_initial_backoff`、`retry_max_backoff`、`dead_letter_topic` 及
  `NewConsumerWithConfig`/`RetryOptionsFromConfig`。
- **MQ 消息大小上限**：新增 `mq.max_message_bytes`（默认 1 MiB），`mq.NewBus`
  在发布前统一校验并返回 `ErrMessageTooLarge`。
- **Redis 空闲连接健康检查**：新增 `redis.idle_check_interval`（默认 30s），
  复用空闲连接前 PING，失败自动重新拨号，避免 Redis 重启/网络空闲后的陈旧连接。
- **通知渠道 SSRF 防护**：Slack/Telegram/Discord/企业微信/钉钉发送器新增
  `BlockPrivateNetworks`，复用安全 Transport，禁止访问内网通知地址。
- **Webhook SSRF 防护**：`webhook.SenderConfig.BlockPrivateNetworks` 复用安全
  Transport，禁止用户可控回调访问内网地址；与自定义 HTTPClient 互斥。
- **下游 SSRF 防护**：`httpx/client` 新增 `BlockPrivateNetworks`，默认 Transport
  拒绝回环/私网/链路本地/CGNAT 地址并禁用环境代理，降低用户可控 URL 访问内网风险。
- **安全事件中间件**：新增 `middleware.SecurityEvents`/`SecurityLog`，将 401/403/
  413/429 拒绝转换为结构化安全事件，支持自定义状态码和代理信任配置。
- **HTTP/gRPC 连接数上限**：新增 `http.max_conns` 与 `grpc.max_conns`，
  通过内部 `netlimit.Listener` 限制同时连接数，避免连接耗尽。
- **全局请求体上限**：新增 `http.max_body_bytes`，服务器在路由前应用
  `BodyLimit`；Content-Length 立即 413，chunked 由读取方统一转换。
- **Redis 连接池上限与超时配置**：`redis.pool_size`/`dial_timeout`/`read_timeout`/
  `write_timeout`；修正内置客户端 `pool_size` 仅限制空闲连接的问题，现在同时限制活跃连接；
- **数据库连接池回收**：新增 `conn_max_idle_time`，默认连接寿命 30m / 空闲 5m，
  补充池参数校验、ORM 测试与数据库文档。
- **gRPC Serve 错误上报**：新增 `Errors()`、`Done()`、`WithListener`；
  异步 Serve 异常将 health 置为 NOT_SERVING，`Stop` 等待 Serve goroutine 退出。
- **gRPC 服务端加固**：新增消息大小、并发流、keepalive 与连接年龄配置，
  超限消息返回 ResourceExhausted，并补充配置校验与文档。
- **HTTP 并发过载保护**：新增 `http.max_inflight_requests`、`httpx.InflightLimit`
  与 `middleware.InflightLimit`；超限返回 503 + Retry-After。
- **下游 HTTP 重定向安全默认值**：`httpx/client` 默认只允许同源重定向，
  新增 `MaxRedirects`（默认 10，<0 禁止），防止跨域泄漏 Authorization/Cookie。
- **HTTP Serve 错误上报**：新增 `Server.Errors()`、`Done()`、`WithListener`；
  异步 Serve 异常自动降级 readiness，`Stop` 等待 Serve goroutine 退出。
- **请求体上限与 413 语义**：新增 `CodePayloadTooLarge`（HTTP 413 /
  gRPC ResourceExhausted）、`middleware.BodyLimit`；Bind 的 JSON/form/multipart
  超限统一返回 413，上传超限同步修正。
- **HTTP 服务加固**：新增 `read_header_timeout`、`max_header_bytes` 与
  `tls.min_version` 配置；TLS 证书在监听前同步加载，证书错误快速失败。
- **Redis 驱动开关**：`redis.driver` 支持 `redisx`（默认）与 `go-redis`；
  `redisx.Client` 统一两套后端，`cache.Open` 自动读取配置，模块无需改代码。
- **依赖内化清单**：新增 `docs/dependencies.md`，记录已内化模块、保留的基础设施
  依赖及验证基线。
- **YAML 解析内化**：`internal/yaml` 内化 go-yaml v3（保留 MIT/Apache 许可），
  `config`、`featureflag`、`i18n` 切换，移除 `gopkg.in/yaml.v3` 依赖。
- **TrueType 解析内化**：PDF 字体改用内置 TrueType 表解析（head/hhea/hmtx/
  maxp/cmap/name），移除 `golang.org/x/image` 依赖。
- **密码学组件内化**：内置 bcrypt/Blowfish 与 RFC 5869 HKDF，`auth` 与 `webpush`
  切换至 `internal/...`，移除 `golang.org/x/crypto` 直接依赖（保留 BSD 许可证）。
- **Redis 客户端内化**：内置 RESP2 `redisx` 覆盖 KV、PTTL、EVAL、SCAN、ZSet、
  WATCH/MULTI/EXEC、Pipeline 与 Streams；`cache`、`auth`、`mq`、`quota`、`signature`、
  `captcha`、`oauth2`、`idempotency`、`featureflag`、`im`、`uploads`、HTTP 限流全部切换，
  `redis/go-redis/v9` 已从根模块与 demo 模块移除。
- **日志轮转内化**：`logx` 使用内置按大小轮转 writer（备份数/保留天数/gzip），
  移除 `gopkg.in/natefinch/lumberjack.v2` 依赖。
- **指标内化**：`metrics` 改为内置 Prometheus 文本格式实现（CounterVec/Gauge/
  HistogramVec、标签、运行时指标），移除 `prometheus/client_golang` 直接依赖。
- **UUID 内化**：新增内置 `uuid`（v4/v3、Parse、Text/SQL 接口），框架业务代码
  移除对 `github.com/google/uuid` 的直接依赖。
- **CLI 内化**：`internal/cli` 使用内置命令树/长参数解析替换 Cobra/pflag，
  支持子命令、必填参数、位置参数校验与 `--help`，移除 Cobra/pflag 依赖。
- **限流器内化**：新增内置 `ratelimit` 令牌桶，HTTP/gRPC/IM 限流切换至内部实现，
  移除 `golang.org/x/time` 依赖。
- **WebSocket 内化**：新增内置 RFC 6455 `websocket` 包（升级、帧、分片、掩码、
  ping/pong、关闭、客户端拨号），`wsx`/`im` 切换至内部实现，移除 gorilla/websocket 依赖。
- **validator 内化**：新增内置 `validator`（required/min/max、gte/lte、oneof、email/url、
  dive、自定义规则），`httpx` 绑定校验切换至内部实现，移除 go-playground/validator 依赖。
- **JWT 内化**：新增内置 `jwt` 包（HS256/384/512、RegisteredClaims、kid、iss/aud/leeway），
  `auth`、HTTP 中间件与 IM 鉴权切换至内部实现，移除 `golang-jwt/jwt/v5` 依赖。
- **cron 内化**：`cronx` 用内置 5 字段 cron 解析/调度替换 `robfig/cron/v3`，支持
  描述符、@every、月份/星期名称、DOM/DOW OR 语义、时区与 SkipIfStillRunning。
- **S3 Multipart 上传**：`storage/s3` 支持创建/上传/列出/完成/取消分片，以及分片预签名
  PUT URL，适合大文件直传与断点重传。
- **PDF 生成**：`pdf` 支持嵌入 TrueType 字体（含中文）、JPEG/PNG 图片（透明 SMask）、
  表格、自动分页报表、多页、文本/段落换行、线条/矩形/颜色、元数据、Flate 压缩与标准 xref。
- **聊天告警通知**：`notify` 提供 Slack、Telegram、Discord、企业微信、钉钉发送器，
  统一 Message/Sender、Markdown、长度校验、超时与 429/5xx 重试。
- **Stripe 支付**：`stripe` 提供 PaymentIntent 创建/查询/确认/捕获/取消、退款、
  Webhook 签名验证、幂等键与可选 429/5xx 重试。
- **腾讯云短信**：`sms.TencentSender` 实现 TC3-HMAC-SHA256 签名、模板参数有序发送、
  SessionContext、ProviderError 与可选 5xx/限流重试。
- **微信小程序**：`wechat` 提供 code2Session、用户数据 AES-CBC 解密与 watermark 校验、
  access_token 缓存、订阅消息（token 失效重试）与手机号获取。
- **用量配额**：`quota` 提供小时/天/月固定窗口、Redis Lua 原子扣减、内存 Store、
  配额 HTTP 中间件与 `X-Quota-*`/429/Retry-After 响应。
- **审计持久化**：`audit.GormStore` 保存审计事件并支持条件查询，`audit.Sink` 提供
  非阻塞队列、批量写入、重试、停机排空与丢弃计数。
- **Meilisearch 搜索适配器**：`search.NewMeilisearch` 实现 `search.Index`，支持文档
  Upsert/批量删除、异步任务等待、过滤/排序/字段限制/分页与 `_rankingScore`。
- **Redis 共享特性开关**：`featureflag.RedisSource` 轮询 Redis JSON 开关配置，
  支持 SHA256 变更检测、失败保留旧配置、空数组清空、多实例共享与组件化启停。
- **运行时诊断端点**：`diagnostics` 提供 Authorizer 保护的 pprof、expvar 与
  构建/运行时信息，支持 profile 时长上限和 pprof-only/expvar-only 构造。
- **HTTP → gRPC Gateway**：`grpcx.Gateway` 将 HTTP/JSON 映射到 unary gRPC 方法，
  支持 protojson、路径/查询参数、Header 白名单、统一错误映射与可选 envelope。
- **HTTP 远程配置**：`config.NewRemote` 轮询 YAML/JSON 配置端点，支持 ETag/Last-Modified
  条件请求、严格校验、原子替换、订阅回调、日志级别切换与超时/响应体上限。
- **SQL 文件迁移**：`orm.LoadMigrationsFS` / `LoadMigrationsDir` 加载 `.up.sql`/`.down.sql`，
  支持多语句、注释、引号与 PostgreSQL dollar quote 拆分，并复用版本记录/事务/回退。
- **微信支付退款**：`wechatpay.CreateRefund` / `QueryRefund` 支持退款申请、幂等退款单号、
  金额校验、退款查询与资金账户选择。
- **HTTP 邮件服务商**：`mailer.SendGridSender` 与 `mailer.MailgunSender` 支持文本/HTML、
  抄送/密送、Reply-To、自定义 Header、附件、429/5xx 重试与 `HTTPError`。
- **上传会话 Redis 存储与清理任务**：`uploads.RedisSessionStore` 共享上传会话元数据，
  `uploads.Janitor` 定期清理过期会话与临时分片，`Manager.Cleanup` 支持手动清理。
- **Redis Streams 消息总线**：`mq.NewRedisBus` 支持广播/消费组、并发消费、XACK、
  pending 消息 XAUTOCLAIM 重投、MAXLEN 近似裁剪、消息 ID 与健康检查，复用现有 Redis 客户端。
- **开放 API 请求签名**：`signature` 实现 HMAC-SHA256 请求签名、时间戳窗口、
  nonce 一次性防重放、静态密钥热轮换、内存/Redis nonce 存储、服务端验证中间件
  与客户端 Signer，支持自定义签名头。
- **大文件分片上传**：`uploads` 提供会话创建、乱序/并发分片、断点续传查询、SHA256
  校验、合并落库、取消与过期清理；最终写入 `storage.Store`，HTTP 端点可直接挂载。
- **API 弃用策略**：`middleware.Deprecated` 发送 Deprecation/Sunset/Link/X-API-Version
  头，支持 Sunset 后返回 410；新增 `errorsx.CodeGone`（HTTP 410 / gRPC NotFound）。
- **Web Push**：`webpush` 实现 VAPID ES256 身份认证、RFC 8291 aes128gcm 载荷加密、
  TTL/Urgency/Topic 头、浏览器通知负载与 404/410 订阅失效识别、可选 5xx/429 重试。
- **邮件模板渲染**：`mailer.Renderer` 支持主题/文本/HTML 模板、自定义函数、
  HTML 自动转义、`missingkey=error`、从目录/文件系统加载，以及 RenderMessage/Send 助手。
- **管理端点**：`admin` 提供受 Authorizer 保护的 cron 任务查看/手动执行、
  worker 统计与聚合健康检查；支持自定义前缀、执行超时与错误状态映射。
- **支付宝开放平台**：`alipay` 实现 RSA2 请求签名、电脑网站/APP/当面付下单、
  交易查询/关闭/退款、同步响应验签与异步通知验签，金额使用字符串元并做格式校验。
- **微信支付 API v3**：`wechatpay` 实现商户请求签名、JSAPI/Native 下单、订单查询/关闭、
  JSAPI 前端调起参数签名、支付通知验签与 AES-256-GCM 资源解密，并校验微信支付
  响应/通知签名与时间戳窗口。
- **数据库读写分离**：`orm.ReadWrite` GORM 插件将 Query/Row 轮询路由到副本，
  写入与事务固定主库；支持 `WithPrimary` 强一致读取、`Ping` 健康检查与副本轮询。
- **动态配置热更新**：`config.Dynamic` 支持 YAML/环境变量热重载、生产严格校验、
  原子快照替换、订阅回调与 panic 隔离、`slog.LevelVar` 日志级别动态切换及手动 Reload。
- **推送通知（FCM + APNs）**：`push` 提供 `Sender` 抽象、内存发送器、FCM HTTP v1
  与 APNs HTTP/2 实现；支持 token/topic、通知/数据消息、高优先级/声音/角标、
  FCM OAuth 与 APNs ES256 provider token 缓存/刷新、5xx/429 重试及永久错误分类。
- **多租户数据隔离**：`tenancy` 提供租户 context、HTTP 中间件与 GORM 插件；
  注册表自动追加查询/更新/删除租户条件、创建写入租户、更新禁止迁移租户，
  缺租户上下文直接报错，系统上下文可显式跨租户。
- **图片处理**：`imagex` 提供带像素/边长上限的安全解码（JPEG/PNG/GIF）、
  contain/cover/exact 双线性缩放、缩略图、裁剪与编码，所有操作保留透明通道。
- **搜索抽象与内存索引**：`search` 定义后端无关 `Index` 接口与 `MemoryIndex`，
  支持中英文分词（CJK 单字+二元组）、BM25 排序、eq/ne/in/比较/prefix/exists 过滤、
  多字段排序、分页与并发读写，可替换为外部搜索引擎实现。
- **敏感字段加密**：`cryptox` 提供 AES-256-GCM 认证加密、AAD 上下文绑定、版本化密文、
  key ID 密钥环与平滑轮换、base64/hex 密钥解析及 JSON/字符串助手。
- **分布式 ID**：`idgen` 提供 Snowflake（节点/序列/时钟回拨保护/时间戳耗尽检测）、
  时间有序 ULID（Crockford Base32、解析与别名兼容）和基于 crypto/rand 的随机短 ID。
- **出站 Webhook**：`webhook.Sender` 支持签名投递（事件 ID、时间戳、HMAC-SHA256）、
  JSON/原始 Body、可配置 Header 与签名头名、5xx/429/网络错误指数退避重试、4xx 拒绝分类
  与 `DeliveryError` 诊断；与入站 `webhook.HMAC` 签名规则一致。
- **特性开关与灰度**：`featureflag` 包支持全局启停、用户/租户白名单与黑名单、
  按用户或租户稳定哈希的百分比灰度、评估原因、context 主体传递，以及 YAML/JSON
  配置文件校验、原子替换与 `FileSource` 热加载组件。
- **S3 兼容对象存储**：`storage/s3` 实现 `storage.Store`/`Lister`，兼容 Amazon S3、
  MinIO、OSS（S3 模式）；支持 SigV4 请求签名、预签名下载 URL、ListObjectsV2、
  HeadBucket 健康检查、STS SessionToken、5xx/429 重试与 PathStyle/虚拟主机两种寻址；
  Put 通过临时文件计算 SHA256，避免大对象全部进内存。
- **Excel（XLSX）读写**：`xlsx` 包零第三方依赖实现 Workbook/Sheet 构建与读取，支持
  多工作表、加粗表头/冻结/列宽、日期与布尔、内联/共享字符串、富文本、稀疏单元格，
  读取带解压、行列、单元格上限与压缩炸弹防护；写出兼容 Excel/WPS/LibreOffice/OpenPyXL。
- **OAuth2 登录**：`oauth2` 包实现授权码 + PKCE 流程，随机一次性 state、可插拔
  memory/Redis 存储、token 交换与刷新、userinfo 标准化、GitHub/Google 预设及
  自定义 mapper；扩展参数无法覆盖 state/redirect_uri/PKCE 等安全字段。
- **短信发送**：`sms` 包统一 `Sender`/`Message` 抽象，支持 E.164 手机号规范化与脱敏；
  内置阿里云短信直连（RPC 签名、业务错误区分、可选退避重试）、通用 Webhook 网关
  （HMAC-SHA256、请求 ID、5xx/429 重试）与内存发送器（开发/测试）。
- **图形验证码**：`captcha` 包提供 5x7 点阵 PNG 验证码，答案只存服务端并一次性消费；
  支持大小写/空白宽容、过期与错误区分、内存/Redis 存储、可配置尺寸/字符集/干扰强度，
  附带 `httpx` 生成端点与登录校验助手。
- **OpenAPI 3.0 文档生成**：`openapi` 包从 `httpx.Router` 路由清单与 Go 类型生成规范，
  自动补齐路径参数、operationId、tag、默认响应与组件 Schema，内置 `/openapi.json` 与
  Swagger UI `/docs`；支持 `validate`/`doc`/`example` 标签映射、递归与内嵌结构体、
  Bearer/API Key 安全方案、自定义挂载路径和离线 UI 资源；脚手架与 demo 默认启用。
- **HTTP Client PATCH 方法**：新增 Patch 便捷调用，复用 JSON、重试、熔断、Request ID
  与 OTel，覆盖部分更新接口。
- **本地对象列表**：可选 Lister 接口支持安全 Prefix、Key 游标、Limit 与修改时间，过滤
  内部临时文件和符号链接，便于后台文件管理与清理。
- **Refresh 续期签名器**：RefreshManager 支持自定义 AccessTokenSigner，续期后使用当前
  kid 签发 Access Token，Secret 与默认签名行为保持兼容。
- **通用顺序流响应**：Ctx.Stream 支持 io.Reader、附件名、Content-Type 和长度，正确维护
  wrote 状态；已写响应后发生错误不再追加 JSON，避免污染部分流内容，非法参数不会残留响应头。
- **REST 常用响应助手**：Ctx.Created 支持 201 与可选 Location，Accepted 返回 202 统一响应，
  NoContent 返回空 204，减少业务手写状态码并校验 Header 注入。
- **HTTP 安全重定向**：Ctx.Redirect 支持常用 3xx 状态和相对/绝对 Location，拒绝非法
  状态、空目标及 CR/LF/NUL 注入，覆盖登录跳转和永久迁移。
- **gRPC Client unary 总超时**：ClientOptions.UnaryTimeout 为一次调用及其全部重试设置
  共享截止时间，避免逐次重试重置超时，stream 与零值兼容行为不变。
- **gRPC unary 执行超时**：NewUnaryTimeout 与 grpc.unary_timeout 限制业务 RPC 执行窗口，
  超时映射 DeadlineExceeded，health 与 stream 不受影响。
- **事务型批量 Upsert**：UpsertBatch 支持同一事务混合新增与冲突更新，保留受控列、
  nil 元素校验和整批回滚，覆盖同步与导入场景。
- **邮件扩展 Header**：Message 支持 Reply-To、Message-ID 和自定义 Header，保留地址校验、
  标准字段防覆盖、重复检测及 Header 注入防护。
- **HTTP Client 响应元数据**：DoRawResponse 返回 2xx 状态、Header 与原始 Body，HTTPError
  同步保留响应 Header，支持 ETag、Location、Retry-After 等协议字段。
- **HTTP Client 重定向策略**：Options.CheckRedirect 支持禁止或限制跳转，3xx 保持统一
  HTTPError 语义，便于控制跨主机认证边界。
- **HTTP Client Cookie 会话**：Options.Jar 支持标准 CookieJar，自动保存并回传登录态，
  保留无状态默认值、重试、超时与 OTel。
- **非负原子扣减**：Repo.SubtractColumn 通过条件 UPDATE 保证库存/余额不为负，区分
  ErrInsufficientAmount 与 ErrNotFound，覆盖并发扣减和原值保护。
- **gRPC 统一业务错误映射**：unary/stream ErrorMapper 默认接入，errorsx、Context 取消和
  超时转换为标准状态，已有 status 保留，日志与指标记录最终状态码。
- **JWT kid 密钥轮换**：TokenKeyring 支持不可变多密钥验签和 kid 签发，HTTP Bearer/
  HttpOnly Cookie 及 gRPC unary/stream 同步接入，保留声明与撤销检查并拒绝未知 kid。
- **WebSocket 消息上限与配置防护**：WithReadLimit 支持调整单帧大小并在超限后断开，
  IM 可透传；非法心跳/大小配置保留安全默认值，避免 ticker panic。
- **SSE 写超时续期**：SetWriteTimeout 在事件、心跳和 Retry 前自动延长写截止时间，
  支持清零，避免长连接被普通 API 的全局写超时提前断开。
- **严格请求绑定**：BindWithOptions 支持拒绝顶层/嵌套未知 JSON 字段及路由级 Body
  上限，默认 Bind 兼容行为不变。
- **限流代理信任边界**：ClientIPFrom 与 RateLimitPerIPWithOptions 可显式忽略/信任代理头，
  防止直连客户端伪造 X-Forwarded-For 绕过 IP 限流；AccessLogWithOptions 同步支持可信
  客户端 IP 记录，并接入 http.access_log_trust_proxy 与脚手架默认值。
- **Worker 最终失败回调**：OnFailure 在重试耗尽后提供任务名、尝试次数和原始错误，
  回调 panic 自动隔离，便于死信记录、告警与补偿。
- **HTTP Client 表单与原始内容**：RawBody/DoRaw 支持 XML、文本和 multipart 等字节，
  PostForm 发送 URL-encoded 表单，保留重试重放、响应上限、熔断与 OTel。
- **gRPC 服务端 TLS/mTLS**：grpc.tls 支持证书/私钥及客户端 CA，最低 TLS 1.2，可强制
  客户端证书；证书错误在监听前失败，客户端使用既有 TLS 凭据直连。
- **HTTP readiness 摘流**：Registry 支持 SetReady，Server 关联后 Start 自动就绪、Stop
  先返回 503/draining 再排空连接，liveness 始终保持 200；http.drain_delay 提供摘流传播窗口。
- **Repo 原子数值增减**：AddToColumn 在数据库执行参数化加减，支持并发计数与库存场景，
  校验列名和零增量并统一缺失记录语义。
- **Repo 软删除恢复**：Restore 仅恢复 deleted_at 非空的记录，统一重复恢复/缺失记录的
  ErrNotFound 语义，避免不同数据库 RowsAffected 差异。
- **通用附件下载**：Ctx.Download 支持 Range、HEAD、条件请求、Content-Type 检测、中文
  文件名及安全响应头，复用标准库流式内容处理。
- **Cron 任务状态查询**：Jobs 返回任务定义、锁配置和下次执行时间，停止后 NextRun 归零，
  便于管理接口与诊断页面展示。
- **Cron 分布式锁自动续约**：RedisLocker 提供 token 校验租约续约，长任务默认按 TTL/3
  续约且可配置间隔，续约失败取消任务 Context，释放前停止续约协程。
- **静态 API Key 热轮换**：StaticAPIKeyStore 支持并发安全的热添加、替换和撤销，复用
  过期配置且仅保存摘要，便于小规模服务无重启轮换。
- **静态 API Key 过期**：`NewStaticAPIKeysWithExpiration` 支持按凭据设置 ExpiresAt，
  过期统一返回 ErrInvalidAPIKey，保留永久凭据与原 API 兼容。
- **泛型 Repo 事务**：`Repo.Tx` 在闭包内复用事务连接，支持提交、业务错误回滚和 panic
  回滚，原始错误与 panic 不额外包装。
- **Repo 条件单查与存在判断**：First 复用 ListCondition 并统一 ErrNotFound，Exists 使用
  SELECT 1 LIMIT 1，覆盖业务唯一键及 UUID 等查询场景。
- **Repo 受控 Upsert**：按数据库唯一冲突列插入或更新，仅覆盖显式允许的字段，校验空模型
  与空列配置，复用多数据库 GORM 方言。
- **定时任务手动执行**：`cronx.Server.Run` 按名称同步运行，复用超时、分布式锁和日志，
  支持锁占用识别与 panic 错误转换。
- **Worker 累计执行统计**：Stats 增加成功、最终失败和实际重试次数，支持失败率与
  重试洪峰监控。
- **缓存 TTL 抖动**：`GetOrLoadWithOptions` 支持在基础 TTL 上增加随机抖动，降低热点缓存
  同时过期造成的回源洪峰，保留永不过期及原 API 行为。

### 加固
- **API Key 空身份防护**：静态凭据写入及 HTTP/gRPC 认证拒绝空 Principal.UserID，
  防止认证器配置遗漏把匿名主体当作已认证服务。
- **启动失败错误链**：启动错误与回滚清理错误通过 errors.Join 同时保留，不再把清理
  错误降级成不可识别的字符串。
- **JWT 空密钥防护**：单密钥签名/验签及 kid 密钥集合统一拒绝空值或纯空白 secret，
  避免部署遗漏产生可伪造 Token。
- **gRPC Bearer 方案兼容**：认证方案按标准大小写不敏感处理，Token 本身继续常量时间比较。
- **gRPC 静态 Token 比较**：Bearer 密钥改为常量时间比较，降低通过响应时间逐字节探测
  服务密钥的风险，认证行为保持不变。
- **超时与依赖错误映射**：CodeUnavailable 对应 503/Unavailable，CodeTimeout 对应
  504/DeadlineExceeded，Context 超时自动归一并保留错误链；From 支持 errors.Join 解包。
- **脚手架 CORS 凭据默认值**：Demo 与新项目使用显式 CORSWithOptions，默认不发送
  Allow-Credentials，旧 CORS API 保持兼容，Cookie 场景需显式开启白名单凭据。
- **请求 ID 输入校验**：仅透传最多 128 个安全链路字符，超长、空白或异常值自动替换
  UUID，避免污染日志、响应头和下游调用。
- **内存限流惰性清理**：RateLimitPerIP 在请求时清理空闲条目，保留 TTL 后重建令牌桶，
  不再为每个中间件永久运行清理 goroutine。
- **Cron 任务名唯一约束**：重复 Add/AddJob 在注册时失败且不修改原任务，避免手动执行、
  分布式锁和监控标签歧义。
- **JWT 主体完整性**：uid 为空时回退标准 sub，支持外部 Token 互操作；uid/sub 均为空或
  空白时拒绝认证，避免无主体 Token 被视为有效身份。
- **gRPC 摘流与强制停机反馈**：Stop 先将 health 切换为 NOT_SERVING，再 GracefulStop，
  超时强制 Stop 后返回 Context 错误并取消阻塞 RPC；新增 Addr 查询实际监听地址。
- **WebSocket 跨站握手防护**：默认恢复同源 Origin 校验，普通 CORS 不再被误认为可保护
  WebSocket；新增显式来源白名单与自定义检查，兼容无 Origin 的非浏览器客户端。
- **应用停机错误聚合**：Shutdown 继续清理全部组件并返回所有带组件名的停止错误，
  支持 errors.Is/As，不再只保留首个无名称错误。
- **HTTP 停机截止时间**：Server.Stop 同时遵守调用方 Context 与 shutdown_timeout，慢请求
  不再绕过 App 外层优雅停机窗口。
- **探活 panic 隔离**：单个依赖 Checker 的 panic 转为该依赖失败，其他依赖正常返回，
  readiness 返回 503 而不导致进程崩溃。
- **MQ 就绪探活**：`mq.BusComponent` 实现 HealthCheck，memory 检查关闭状态，Kafka
  通过 Metadata 验证 broker。
- **Repo 同值更新**：RowsAffected=0 时补查主键，避免 MySQL 无变化更新被误判为记录不存在。
- **MemoryBus 背压与生命周期**：队列满返回 `ErrSubscriberQueueFull` 供 Outbox 重试，
  订阅 stop/Close 幂等唤醒消费 goroutine，避免静默成功和泄漏。
- **Consumer 优雅停机**：停止接收新消息后等待活跃 handler 完成，支持重复 Stop、
  超时返回及并发发布/停止安全。

### 加固
- **ORM SQL 脱敏**：GORM Trace 对单引号/dollar-quoted 字面量统一替换，驱动错误同步
  脱敏，保留 SQL 结构和位置参数。

### 加固
- **自动会话登记**：RefreshOptions 可接入 SessionRegistry，Issue/Refresh 自动登记 Access
  与 Refresh，避免手动遗漏。
- **完整全部下线**：SessionRegistry 支持登记 refresh 摘要，RevokeAll 同时撤销 Access
  和 Refresh，并修正单会话 Remove 的哈希 key。

### 加固
- **验证码重发保护**：按用户+用途建立索引，重发自动作废旧码，支持 RevokeAll 并同步
  清理过期索引。

### 加固
- **登录锁定故障策略**：LoginGuard 默认 Redis 故障 fail-closed，可选 FailOpen 跳过锁定，
  Check/Fail/Succeed 行为一致。
- **Outbox 就绪探活**：复用表结构校验并增加 MaxPending 阈值，缺表或积压时 readiness
  失败。
- **SMTP 就绪探活**：复用 TLS/认证连接完成问候与 QUIT，不发送邮件，支持 readiness。
- **本地存储探活**：`storage.Local.HealthCheck` 通过临时文件创建、写入和删除验证根
  目录可写，支持 readiness。
- **探活缓存控制**：liveness/readiness 响应统一 `Cache-Control: no-store`，避免旧结果被
  缓存复用。
- **探活注册防护**：空名称和 nil Checker 自动忽略，注册与检查可并发执行。
- **Outbox 启动校验**：Start 先做轻量表结构查询，缺表或连接失败直接拒绝启动，避免后台
  隐藏配置错误，同时不阻塞在途发布的停机取消。
- **Redis 分布式锁**：空名称/非正 TTL 拒绝，sync.Once 并发安全释放，独立 Context 解锁
  并保留 token 校验。
- **Readiness 并发探活**：依赖同时检查，5 秒/父 Context 统一超时，未完成项立即失败，
  避免慢依赖串行阻塞就绪检查。
- **HEAD 路由**：Router 和 Group 支持 HEAD 注册，适用于健康检查及资源元信息接口。
- **迁移执行命令**：生成 `cmd/migrate`，支持 up/status/down 和自定义配置，registry 增加
  Status 助手，完整工作流实测。
- **邮箱数字验证码**：6 位验证码、用途隔离、TTL、摘要存储、原子一次性消费和主动撤销。
- **邮件附件**：multipart/mixed、Base64 附件、自定义 Content-Type、安全文件名及路径/
  Header 注入校验。
- **Worker 状态统计**：Stats 提供 worker、排队、活跃任务和停止状态，支持积压监控。
- **Worker 任务超时**：TaskTimeout 限制每次尝试并触发既有重试，负数配置拒绝，兼容
  优雅停机。
- **动态日志级别**：`NewWithLevelController` 和 `WithLevelController` 支持并发安全
  LevelVar、运行时 debug/info/warn/error 切换及子 Logger 共享。
- **Repo 乐观锁**：UpdateVersion 按版本更新并自动递增，区分不存在与版本冲突，避免
  并发覆盖且不修改调用方 patch。
- **Repo 批量操作**：事务 CreateBatch、DeleteByIDs，重复 ID 去重及任何失败/缺失整批回滚。
- **可配置 CORS**：Origin/方法/请求头白名单、凭据、暴露头、MaxAge、预检校验和 Vary 合并。
- **可配置安全响应头**：CSP、Permissions-Policy、Referrer-Policy、Frame-Options 和 HSTS
  子域/preload，零值兼容并防止响应头换行注入。
- **JWT 声明校验**：可选 Issuer、Audience、Leeway，接入 HTTP/unary/stream 并支持撤销器。
- **自定义校验注册**：`httpx.RegisterValidation` 复用 Bind/BindQuery，支持业务标签、
  空参数检查和原子重复注册保护。
- **租户边界拦截器**：统一 CheckTenant、HTTP 路由参数匹配、RequireTenant 及 gRPC
  unary/stream 非空租户校验。
- **多租户身份**：标准 Claims/Principal 支持 TenantID，提供租户签发、Refresh 保留、
  上下文读取及审计字段。
- **上传安全选项**：MIME 魔数与扩展名白名单、实际写入大小限制、随机安全文件名及
  失败/超限清理，保留 SaveUpload 兼容。
- **Outbox 运维接口**：Pending/Published/Failed/Leased 统计、事件查询及失败事件
  RetryNow 人工恢复。
- **gRPC unary 幂等**：Principal+方法+key 合并并发调用、protobuf 响应重放、类型工厂、
  请求冲突检测及失败释放。
- **用户会话注册表**：按用户记录 JTI 与过期时间、会话列表、单会话撤销、WATCH 事务
  全部下线及过期清理。
- **密码强度策略**：可配置字符数、大小写、数字、符号和 72 字节限制，支持 Unicode
  及机器可读 PasswordRuleError。
- **登录失败锁定**：Redis 多实例失败计数、阈值临时锁定、Retry-After、到期解锁和成功清零。
- **一次性恢复码**：128 位随机码、SHA-256 摘要、Redis 原子消费、主动撤销及并发复用拒绝。
- **TOTP 二次验证**：RFC 6238、160 位 Base32 密钥、6/8 位动态码、时间窗、常量时间
  比较和 otpauth provisioning URL。
- **Access/Refresh Token**：短期 JWT、长期 refresh 摘要存储、Redis 原子一次性轮换、
  并发复用拒绝和主动撤销。
- **私有对象签名 URL**：对象 key+过期时间 HMAC-SHA256、路径单次转义、常量时间校验、
  防篡改和过期拒绝。
- **CSRF 双提交防护**：随机值+时间戳+HMAC 签名，Cookie/Header 常量时间比对、过期
  校验、安全方法放行和签发 Cookie。
- **JWT Cookie 认证**：HttpOnly Cookie 写入/清除、Bearer 优先、Cookie 兜底、SameSite=Strict
  及撤销检查，支持浏览器 logout。
- **gRPC 限流**：unary/stream 共享令牌桶，建立频率限制、ResourceExhausted 和 health
  放行，兼容 Stream 指标。
- **gRPC Stream 指标**：`NewStreamMetrics` 记录方法、最终状态码和总耗时，活跃流 Gauge
  及 panic 正确归类，模板和 demo 默认接入。
- **gRPC Stream 保护**：recovery、访问日志、静态 Token、JWT/撤销、API Key、RBAC 和
  `WithStreamInterceptor` 装配，Principal 注入真实流 Context。
- **日志脱敏**：可组合 slog RedactHandler，支持敏感字段、嵌套 Group、WithAttrs、URL
  查询参数和 Header 副本脱敏。
- **事务型 Inbox**：Consumer+EventID 数据库唯一约束、消费记录与业务更新原子提交、
  失败整体回滚、Payload 冲突检测及历史清理。
- **国际化**：YAML 文案包、Accept-Language q 协商、地区/基础/默认语言回退、请求级
  翻译及 Content-Language/Vary。
- **ETag 缓存协商**：GET/HEAD 强 SHA-256 ETag、If-None-Match/304、业务 ETag 保留、
  有限缓冲及大响应/SSE 让位。
- **CRUD 列表生成增强**：默认 cursor、显式 page 兼容、白名单 sort 和文本 q 搜索；
  无字符串字段模型自动省略搜索，生成包真实编译验证。
- **gzip 响应压缩**：Accept-Encoding/q 值协商、最小阈值、文本类型判断、Vary、流式
  Flush 与 SSE/WebSocket 让位。
- **迁移 CLI**：`rapidgo gen migration` 生成 UTC 毫秒版本、独立 Up/Down 文件和集中
  注册助手，拒绝重复版本且不覆盖已有代码。
- **统一请求绑定**：`Ctx.Bind` 支持 JSON、URL-encoded 和 multipart 表单，复用 form 标签、
  标量转换、重复/逗号数组和 validator。
- **安全列表查询**：`orm.OrderBy` 排序白名单、`Filters` 精确过滤、`Search` 多列 LIKE
  搜索及 `%`、`_`、反斜杠字面转义。
- **JWT 注销撤销**：标准 Claims 自动 JTI，Redis 撤销器支持 TTL，HTTP/gRPC 撤销检查及
  当前 Token 注销助手。
- **CSV 报表导出**：流式响应、UTF-8 BOM、中文附件名、公式注入防护、标准转义及 Flush
  错误检查。
- **MQ 消费幂等**：`mq.NewIdempotentHandler` 按命名空间和事件 ID 合并并发消费、成功
  去重、失败释放重试，复用 memory/Redis 原子存储。
- **Redis 分布式限流**：Lua 原子固定窗口、跨实例计数、按 IP/Principal、自定义主体、
  标准额度 Header、Retry-After 及 fail-open/fail-closed。
- **业务审计中间件**：记录 Principal、角色、路由模板、状态、耗时、IP 和请求 ID，支持
  结构化日志及自定义数据库/MQ Sink，默认聚焦写操作。
- **SSE 事件流**：支持事件 ID、类型、多行 Data、JSON、注释心跳、重连间隔和立即 Flush，
  Timeout/Recovery 包装器同步补齐流式转发。
- **Bulkhead 并发隔离**：固定并发、有界等待队列、满员快速失败、Context 取消及幂等
  释放，接入 HTTP Server 中间件和 HTTP Client。
- **三态熔断器**：支持 closed/open/half-open、代际凭证、连续失败阈值、半开并发探测、
  取消释放，并接入 HTTP Client 的 429/5xx/网络故障统计。
- **gRPC Client**：显式 TLS/Insecure、Bearer/API Key unary+stream metadata、OTel、按方法
  幂等重试、可配置重试码和退避取消。
- **服务间 API Key**：高熵 key 生成、摘要索引认证器、HTTP/gRPC Principal 注入及 RBAC
  复用，区分无效密钥和认证依赖故障。
- **游标分页**：`orm.Repo.ListCursor` 提供数值主键倒序游标、size+1 检测、版本化
  next_cursor 与非法游标校验，避免深 OFFSET。
- **Webhook 安全接入**：HMAC-SHA256 签名、常量时间校验、时间戳重放窗口、Body 恢复
  HTTP 中间件及大小限制。
- **一次性安全令牌**：`auth.RandomToken` 提供 256 位 URL 安全随机令牌，`HashToken`
  与 `VerifyTokenHash` 支持摘要存储、唯一索引和常量时间校验。
- **后台 Worker Pool**：固定并发、有界队列背压、指数退避重试、panic 恢复、正常停机
  排空及 Submit/Stop 并发保护。
- **SMTP 邮件通知**：支持文本/HTML alternative、抄送/密送、地址去重、STARTTLS/隐式
  TLS、超时取消、中文编码及 Header 注入防护。
- **对象存储**：`storage.Store` 与本地驱动支持安全 key、流式读写、大小限制、原子覆盖、
  失败保留旧文件、幂等删除及公开 URL。
- **bcrypt 密码安全**：`auth.HashPassword`、`ComparePassword`、`PasswordNeedsRehash`
  支持安全哈希、错误分类和成本升级，演示登录不再进行明文密码比较。
- **版本化数据库迁移**：`orm.Migrator` 支持按版本执行、同事务版本记录、重复跳过、
  状态查询、失败回滚及最高版本 Down 回退。
- **下游 HTTP Client**：`httpx/client` 提供 JSON 编解码、超时、有限退避重试、幂等
  方法策略、请求体重放、响应大小限制、Request ID 与 OTel Transport。
- **泛型 Cache-Aside**：`cache.GetOrLoad` 支持 JSON 缓存回源、同进程并发 miss 合并、
  等待方独立取消、失败重试及指针空结果缓存。
- **MQ 消费重试与死信**：`mq.NewRetryHandler` 提供指数退避、有限重试、永久错误跳过、
  死信发布及标准重试元数据，支持停机取消退避。
- **HTTP 幂等中间件**：基于 `Idempotency-Key` 合并并发请求并重放响应，按用户和路由
  隔离、检测请求指纹冲突，提供 memory/Redis 存储，5xx 自动释放以便重试。
- **统一认证授权**：标准 JWT Claims 增加角色与权限，HTTP 路由级、gRPC 全局及方法级
  RBAC 共用 `auth.Requirement`，支持自定义 Claims、组合策略与 `*` 通配符。
- **事务型 Outbox**：`outbox.Relay` 支持业务数据与消息同一事务落库、后台至少一次
  投递、指数退避、多实例租约、稳定事件 ID 与已投递历史清理；接入说明见
  `docs/outbox.md`。

## v0.4.0（2026-11-29）

### 新增
- **JWT 完整登录流程**：demo 内置 login 端点（签发 token）+ 受保护路由组
  （users CRUD 移入 JWT 保护，`/api/v1/me` 返回当前身份），
  无 token 访问返回 40100。
- **IM 私聊离线消息**：私聊落库（合成房间 `p:<双方>`，接收者列
  recipient——避开 SQLite 保留字），接收者下次连接时经 `sync` 帧拉取
  最近私聊历史；ack 携带 `delivered_local` / `recipient_online`。
- **gRPC 服务端流**：`StreamOrders` 分批遍历推送（batch 上限 200），
  客户端流式消费验证；proto 与 examples/grpc 同步更新。
- **集成测试基建**：`docker-compose.yml`（MySQL 8 / Redis 7 / Kafka KRaft）、
  `integration/` 环境门控测试（`RAPIDGO_IT_*` 未设置自动跳过）、
  Makefile `integration` / `integration-down` 目标。
- **Makefile**：`cover`（覆盖率报告）、`release`（ldflags 注入 GitCommit）目标。

### 加固
- `App.Register` 重复组件名告警；IM 房间人数上限（`im.max_room_members`）。

## v0.3.0（2026-11-29）

### 新增
- **gRPC 业务服务闭环**：模板内置示例 proto（`api/order/v1/order.proto`）与
  buf 配置；`buf generate` 一键生成；examples/grpc 提供 OrderService 实现
  与客户端示例（`cmd/grpcclient`），错误码与 gRPC status 映射打通。
- **orm 泛型仓储**：`orm.Repo[T]`（Create/GetByID/List/Update/Delete/Count/Q），
  统一 `ErrNotFound` 业务错误（直接映射 40400/HTTP 404）；`orm.Timestamps`
  可嵌入时间戳组（含软删除）。
- **日志文件轮转**：`log.output` 配置文件路径，lumberjack 按大小/数量/天数
  轮转并压缩。
- **httpx 能力**：`Ctx.BindQuery`（query 参数绑定 + validate）、
  `Ctx.SaveUpload`（文件上传：大小限制、文件名清洗、随机前缀防覆盖）、
  `middleware.JWTWithClaims`（自定义 Claims 泛型取回 `ClaimsFromT`）、
  `middleware.RateLimitPerIP`（按 IP 令牌桶 + 空闲清理）、access log 增加
  `client_ip`（X-Forwarded-For/X-Real-IP 解析）。
- **IM 私聊**：chat 帧带 `to` 字段（room 留空），本地直投 + 总线定向扇出
  （跨节点按 nodeID 去重，多节点可送达），ack 携带 `delivered_local` 与
  `recipient_online`；`im.JWTAuthenticator` 内置 JWT 鉴权器一行接入；
  管理端点 `im.RegisterAdminRoutes`（房间成员/全局在线数）。
- **集成测试**：App + HTTP + db 真实起服/探活/优雅停机全链路测试；
  httptestx 自测。
- **依赖漏洞审计**：govulncheck 纳入 CI；升级 gorilla/websocket（修复
  GO-2026-6278）、klauspost/compress；工具链锁定 go1.27.4（修复标准库
  net/http、crypto/tls 等多项漏洞）。当前代码受影响漏洞数为 0。

## v0.2.0（2026-11-29）

### 新增
- 可观测性：Prometheus 指标（HTTP/gRPC/WS，路由模板低基数标签）、
  `/healthz` liveness + `/readyz` readiness 聚合探活、OpenTelemetry
  链路追踪（OTLP，未启用零开销）、pprof 端点、启动横幅版本号。
- 可靠性：HTTP 同步监听（fail fast）、kafka writer 按 topic 复用连接、
  处理器错误分级日志（5xx 含 cause）、TLS、SecurityHeaders、超时中间件
  对 WebSocket Hijack 让位。
- 数据层：`db.WithCtx` 上下文传播、`db.Tx` 事务助手、slog 慢查询日志。
- 任务：cronx 任务超时 + `cache.RedisLocker` 分布式锁。
- 安全：生产环境启动强制校验（JWT 密钥/IM 鉴权模式/日志级别）；
  IM Authenticator 接口、上行限流、连接上限、ping 心跳续期 presence。

## v0.1.0（2026-11-28）

首个可用版本：App 生命周期、config、logx、errorsx、httpx + 7 中间件、
orm（sqlite/mysql/postgres）、cache、cronx、grpcx、wsx、mq（memory/kafka）、
im（房间聊天/历史同步/presence/跨节点扇出）、CLI（new/gen crud/module/proto/run/version）、
模板工程、demo 端到端验证。
