# RapidGo

一套支持多种服务类型（REST API / gRPC / 定时任务 / WebSocket / IM / MQ 消费）的
Golang 快速开发框架：**框架库 + CLI 脚手架 + 模板工程**三件套，约定优于配置，
开箱即可运行（默认 sqlite + 进程内消息总线，零外部依赖）。

## 生产就绪

- `rapidgo doctor --format json`：上线前检查 TLS 证书/CA、JWT、CORS、DB/Redis、MQ、凭据与超时配置
- 生产检查清单、TLS/mTLS 轮换、SLO 与告警规则
- 证书/客户端 CA 过期指标与分级告警

## 快速验证

```bash
make verify
```

依次执行 build、vet、全量测试、race 测试与 demo 模块编译；也可单独运行 `make test`/`make race`。详见 [验证与质量门禁](docs/verification.md)。

## 特性

- **可观测性**：HTTP/gRPC/DB/Redis/MQ/Outbox/Worker/Cron/上传指标，业务自定义
  Counter/Gauge/Histogram，安全/登录/刷新/TOTP/密码事件，TLS 与服务端/客户端 CA 过期时间；
  `/metrics` 兼容器指标与业务指标。
- **统一 App 生命周期**：一个进程托管多种组件（HTTP/gRPC/cron/IM/MQ 消费者），
  按注册顺序启动、逆序优雅停机，信号（SIGINT/SIGTERM）驱动；HTTP 监听同步建立
  （地址冲突启动即报错）。
- **标准库 HTTP 内核**：基于 Go 1.22+ `net/http` 增强路由（`GET /users/{id}`），
  路由分组 + 中间件链 + 统一响应 `{"code","msg","data"}` + 请求校验；支持
  [SSE 实时事件流](docs/sse.md)（写超时续期）、通用 Stream、Created/Accepted/NoContent 与安全重定向、流式 [CSV 报表导出](docs/csv.md)、Range 附件下载，以及
  JSON/表单[统一绑定](docs/binding.md)，可选严格字段与路由级 Body 上限；
  内置[结构体标签校验](docs/validation.md)。
- **OpenAPI 文档**：从已注册路由与 Go 类型生成 OpenAPI 3.0 规范，自动补齐路径参数、
  operationId、tag 与组件 Schema，内置 Swagger UI（`/docs`）；支持 `validate` 标签映射、
  递归/嵌套类型、Bearer/API Key 安全方案和离线 UI 资源。详见 [docs/openapi.md](docs/openapi.md)。
- **下游 HTTP Client**：JSON/表单/原始字节编解码、完整响应元数据、Cookie 会话、重定向控制、超时、有限退避重试、幂等方法策略、请求 ID、
  OTel 传播、三态[熔断器](docs/circuit-breaker.md)与[并发隔离](docs/bulkhead.md)。
  详见 [docs/http-client.md](docs/http-client.md)。
- **PDF 生成**：内置 TrueType 解析（支持中文）、JPEG/PNG 图片与透明 SMask、表格、
  自动分页报表、多页、文本/段落换行、线条矩形、颜色与元数据，零外部服务依赖。
  详见 [docs/pdf.md](docs/pdf.md)。
- **Excel 读写**：零第三方依赖的 XLSX 构建与读取，支持多工作表、表头加粗/冻结、
  列宽、日期/布尔/数字、内联与共享字符串、富文本、稀疏单元格，以及解压/行列/单元格
  上限防护。详见 [docs/xlsx.md](docs/xlsx.md)。
- **开放 API 请求签名**：HMAC-SHA256 请求签名、时间戳窗口、nonce 防重放、
  静态密钥轮换与 Redis nonce 存储，提供验证中间件与客户端 Signer。
  详见 [docs/signature.md](docs/signature.md)。
- **大文件分片上传**：创建会话、乱序/并发分片、断点续传查询、SHA256 校验、
  合并落库、取消与过期清理，最终写入 `storage.Store`；支持 Redis 会话存储与
  定期清理任务。详见 [docs/uploads.md](docs/uploads.md)。
- **对象存储**：统一 Store 接口与安全本地驱动，支持流式读写、原子覆盖、大小校验、
  前缀游标列表、路径穿越防护、公开 URL 和私有对象限时签名 URL；新增 S3/MinIO/OSS
  兼容驱动，支持 SigV4 签名、ListObjectsV2、预签名下载 URL、Multipart 分片上传与
  分片预签名 URL。详见
  [docs/storage.md](docs/storage.md) · [docs/s3.md](docs/s3.md)。
- **邮件通知**：SMTP 文本/HTML、抄送/密送、Reply-To/Message-ID/自定义 Header、附件、
  STARTTLS/隐式 TLS、超时取消与 Header 注入防护；`mailer.Renderer` 支持主题/文本/HTML
  模板、自动转义与 missingkey 校验；另内置 SendGrid v3 与 Mailgun HTTP 发送器。
  详见 [docs/mailer.md](docs/mailer.md)。
- **聊天通知**：Slack、Telegram、Discord、企业微信、钉钉 Webhook，统一 Sender、
  Markdown/文本、长度校验、超时与 429/5xx 重试。详见 [docs/notify.md](docs/notify.md)。
- **短信通知**：统一 `Sender` 抽象与 E.164 手机号规范化/脱敏，内置阿里云短信直连
  （RPC 签名）、腾讯云短信（TC3-HMAC-SHA256）、通用 Webhook 网关（HMAC-SHA256、
  指数退避重试）与内存发送器。详见 [docs/sms.md](docs/sms.md)。
- **内置中间件**：Recovery、RequestID、AccessLog、[CORS 白名单](docs/cors.md)、Timeout（竞态安全）、
  RateLimit（内置令牌桶 + [Redis 分布式](docs/rate-limit.md)、可配置代理信任）、AccessLog（可配置代理信任）、JWT、SecurityHeaders、
  [gzip 压缩](docs/compression.md)、[ETag/304](docs/etag.md)、业务[审计](docs/audit.md)
  与异步数据库审计 Sink。
- **统一认证授权**：内置 JWT（Bearer/HttpOnly Cookie、kid 多密钥轮换及续期签名器、HS256/384/512）、Access/Refresh 原子轮换与支持过期、热轮换的服务间 API Key，HTTP 路由级与 gRPC 方法级 RBAC，
  支持自定义 Claims、组合策略、管理员通配符及摘要密钥索引。详见 [docs/auth.md](docs/auth.md)。
- **OAuth2 登录**：授权码 + PKCE + 一次性 state，内置 GitHub / Google 预设，
  支持 token 交换、刷新与 userinfo 标准化，自定义 mapper 适配非标准提供商。
  详见 [docs/oauth2.md](docs/oauth2.md)。
- **特性开关 / 灰度**：全局启停、用户/租户白名单与黑名单、按用户或租户稳定分流的
  百分比灰度、YAML/JSON 文件热加载、Redis 共享开关源与评估原因追踪。
  详见 [docs/feature-flag.md](docs/feature-flag.md)。
- **推送通知**：统一 `Sender` 抽象，内置 FCM HTTP v1、APNs HTTP/2 直连与
  Web Push（VAPID + aes128gcm）；支持 token/topic、通知与数据消息、高优先级/
  声音/角标、token 缓存与自动刷新。详见 [docs/push.md](docs/push.md) ·
  [docs/webpush.md](docs/webpush.md)。
- **微信小程序**：code2Session 登录、用户数据解密、access_token 缓存、订阅消息、
  手机号获取与 token 失效重试。详见 [docs/wechat-miniprogram.md](docs/wechat-miniprogram.md)。
- **Stripe 支付**：PaymentIntent 创建/查询/确认/捕获/取消、退款、Webhook 签名验证、
  幂等键与可选重试。详见 [docs/stripe.md](docs/stripe.md)。
- **支付宝开放平台**：RSA2 请求/响应/通知验签，电脑网站/APP/当面付下单、
  查询、关闭、退款。详见 [docs/alipay.md](docs/alipay.md)。
- **微信支付 API v3**：商户请求签名、JSAPI/Native 下单、查询/关闭订单、
  退款/退款查询、JSAPI 调起参数、通知验签与 AES-256-GCM 解密。
  详见 [docs/wechatpay.md](docs/wechatpay.md)。
- **多租户隔离**：租户上下文 + GORM 插件，自动为注册表追加查询/更新/删除条件、
  创建时写入租户并禁止搬迁；无租户上下文直接报错，支持系统上下文与 HTTP 中间件。
  详见 [docs/tenancy.md](docs/tenancy.md)。
- **敏感字段加密**：AES-256-GCM 认证加密、AAD 字段/租户绑定、版本化密文与
  多密钥平滑轮换，适合手机号/证件号等落库加密。详见 [docs/cryptox.md](docs/cryptox.md)。
- **图片处理**：安全解码（像素/边长上限）、双线性缩放（contain/cover/exact）、
  缩略图、裁剪与 JPEG/PNG/GIF 编码，适合头像与上传图片。
  详见 [docs/imagex.md](docs/imagex.md)。
- **搜索**：后端无关 `Index` 抽象 + 内存倒排索引（中英文分词、BM25、过滤/排序/分页），
  内置 Meilisearch 适配器；可继续实现 Elasticsearch 等后端。详见 [docs/search.md](docs/search.md)。
- **分布式 ID**：Snowflake（41 位时间 + 10 位节点 + 12 位序列、时钟回拨保护）、
  ULID（时间有序 26 位字符串）、加密随机短 ID。详见 [docs/idgen.md](docs/idgen.md)。
- **图形验证码**：服务端生成随机字符 PNG，答案仅存服务端并一次性消费；大小写/空白宽容、
  过期与错误区分、内存/Redis 存储、可配置尺寸/字符集/干扰强度，适合登录与敏感操作。
  详见 [docs/captcha.md](docs/captcha.md)。
- **HTTP/gRPC 幂等**：`Idempotency-Key` 防重复提交，支持并发请求合并、响应重放、
  请求指纹冲突检测、protobuf 响应及内存/Redis 存储。详见 [docs/idempotency.md](docs/idempotency.md)。
- **读写分离**：`orm.ReadWrite` GORM 插件将查询/Row 轮询路由到副本，写入与事务走主库，
  支持 `WithPrimary` 强一致读取与 `Ping` 健康检查。详见 [docs/read-write.md](docs/read-write.md)。
- **多驱动 ORM**：GORM 封装，sqlite/mysql/postgres 一键切换，启动自动建表，
  连接池寿命/空闲回收（[数据库连接池](docs/database.md)）、慢查询日志、事务助手（`DB/Repo.Tx`）、
  请求上下文传播（`db.WithCtx`）；支持 Go/SQL
  文件版本化迁移、状态查询和回退，详见 [docs/migrations.md](docs/migrations.md)；泛型 Repo 支持偏移与
  [游标分页](docs/pagination.md)、白名单[排序过滤与搜索](docs/query.md)、条件单查/存在判断、
  软删除恢复、原子数值增减、非负库存扣减与单笔/批量受控 Upsert。
- **缓存助手**：Redis KV/JSON、分布式锁、泛型 Cache-Aside `GetOrLoad`、进程内并发
  回源合并、空结果缓存与 TTL 抖动。详见 [docs/cache.md](docs/cache.md)。
- **HTTP → gRPC Gateway**：显式路由映射 HTTP/JSON 到 unary gRPC 方法，支持
  protojson、路径/查询参数、Header 白名单、统一错误映射与可选 envelope。
  详见 [docs/grpc-gateway.md](docs/grpc-gateway.md)。
- **gRPC 组件**：服务端 TLS/mTLS、消息/并发流/keepalive 上限（[gRPC 服务加固](docs/grpc-server.md)）、unary 超时、统一业务错误映射、默认 health + reflection、停机 NOT_SERVING 摘流与可超时强制的优雅停机，recovery/访问日志/token 鉴权/
  Prometheus 指标/OTel 追踪拦截器；unary/stream 限流与[认证授权](docs/grpc-stream.md)同步覆盖；
  客户端支持 TLS、Bearer/API Key、stream metadata、unary 总超时与按方法幂等重试，详见
  [docs/grpc-client.md](docs/grpc-client.md)。
- **定时任务**：内置 5 字段 cron + @every 解析与调度，任务级 recover、防重入、
  任务超时、任务状态查询、按名称手动执行、Redis 分布式锁与自动续约（多实例单节点执行）。
  详见 [docs/cron.md](docs/cron.md)。
- **后台 Worker Pool**：固定并发、有界队列背压、失败重试、最终失败回调、panic 恢复、
  停机排空和成功/失败/重试累计统计，适合轻量本地异步任务。详见 [docs/worker.md](docs/worker.md)。
- **WebSocket / IM**：内置 RFC 6455 实现（无 gorilla 依赖）+ 连接中心（房间、心跳、
  广播、连接上限、消息大小限制、同源 Origin 防护）+ 完整 IM 服务层
  （协议、鉴权器接口、用户级上行限流、消息落库与历史同步、Redis/内存在线状态、
  ping 心跳续期、基于 MQ 的跨节点扇出，可横向扩容）。详见 [docs/im.md](docs/im.md)。
- **消息总线**：统一 `Bus` 接口，memory（默认，广播）、kafka（消费组、writer
  连接复用）与 Redis Streams（消费组、pending 重投、MAXLEN）三种实现，消费者即组件；
  支持指数退避重试、永久错误、死信投递、事件 ID 幂等去重与活跃 handler 优雅停机，
  详见 [docs/mq.md](docs/mq.md)。
- **事务型 Outbox**：业务数据与消息同事务提交，后台 Relay 至少一次投递、指数退避
  重试、多实例租约、状态统计、人工重试与历史清理，稳定事件 ID 方便消费者幂等。详见
  [docs/outbox.md](docs/outbox.md)。
- **事务型 Inbox**：消费者+事件 ID 数据库唯一约束，消费记录与业务更新同事务提交或
  回滚，适合资金、库存等强一致消费。详见 [docs/inbox.md](docs/inbox.md)。
- **供应链安全**：GitHub Actions 运行 govulncheck/gosec，Dependabot 每周更新（[说明](docs/supply-chain.md)）
- **可观测性**：内置 Prometheus 文本格式指标、[告警规则示例](docs/alerting.md)、[Grafana 面板](docs/dashboards.md)、[SLO/错误预算](docs/slo.md)、[生产检查清单](docs/production-checklist.md)、[TLS 轮换](docs/tls-rotation.md)、[业务指标](docs/business-metrics.md)（HTTP/gRPC/WS、活跃 stream，路由模式低基数标签）、
  `/healthz` liveness + `/readyz` readiness 依赖探活聚合与可配置停机摘流等待、OpenTelemetry 链路追踪
  （OTLP，未启用零开销）、pprof、慢查询/处理器错误分级日志。
  详见 [docs/observability.md](docs/observability.md)。
- **安全/可用性**：TLS 1.2/1.3、请求头/超时/请求体加固、并发过载保护与异步 Serve 错误上报（[HTTP 服务加固](docs/http-server.md)）、[HTTP/gRPC 安全事件](docs/security-events.md)、[安全事件响应 Runbook](docs/security-runbook.md)、下游 [SSRF 防护](docs/http-client.md#ssrf-防护)（含[出站 Webhook](docs/webhook.md#ssrf-防护)、[通知渠道](docs/notify.md#ssrf-防护)、[短信网关](docs/sms.md#网关-url-ssrf-防护)、[Web Push](docs/webpush.md#ssrf-防护)、[邮件 HTTP 端点](docs/mailer.md#端点-ssrf-防护)）、可配置 [SecurityHeaders/CSP/HSTS](docs/security-headers.md)、bcrypt 密码哈希与强度策略、TOTP 二次验证与一次性恢复码、Redis 登录失败锁定、一次性随机令牌及哈希存储、
  JWT JTI/Redis 注销撤销与用户会话管理、[日志脱敏](docs/logging.md)、[CSRF 双提交](docs/csrf.md)、
  Webhook HMAC 验签与时间戳重放窗口（[docs/webhook.md](docs/webhook.md)）、出站 Webhook
  投递（事件 ID、签名、5xx/429 重试）、生产环境
  启动强制校验（JWT 密钥、IM 鉴权模式、日志级别等违规即拒绝启动）。
- **API 弃用策略**：`middleware.Deprecated` 设置 Deprecation/Sunset/Link 头，
  截止后可选 410 Gone，新增 `errorsx.CodeGone`。详见 [docs/api-deprecation.md](docs/api-deprecation.md)。
- **用量配额**：按小时/天/月固定窗口扣减配额，Redis Lua 原子多实例共享、
  内存实现、HTTP 中间件与 `X-Quota-*`/429 响应。详见 [docs/quota.md](docs/quota.md)。
- **运行时诊断**：受 Authorizer 保护的 pprof、expvar 与构建/运行时信息端点，
  支持 profile 时长限制与单模式启用。详见 [docs/diagnostics.md](docs/diagnostics.md)。
- **管理端点**：受认证保护的 cron 查看/手动执行、Worker 统计与聚合健康检查，
  Authorizer 必填，支持自定义前缀与执行超时。详见 [docs/admin.md](docs/admin.md)。
- **CLI 脚手架**：`rapidgo new` 生成完整工程，`rapidgo gen crud` 生成实体
  model + handler，自动注册路由并登记 AutoMigrate；`rapidgo gen migration` 生成
  版本化迁移及 `cmd/migrate` up/status/down 命令；`rapidgo gen proto` 执行 protoc 生成 gRPC 代码；
  命令树与长参数解析内置，不依赖 Cobra/pflag。详见 [docs/cli.md](docs/cli.md)。
- **配置系统**：YAML + `RAPIDGO_<段>_<字段>` 环境变量覆盖，敏感信息不进仓库；
  `config.Dynamic` 支持文件热更新，`config.Remote` 支持 HTTP(S) 远程配置轮询
  （ETag/Last-Modified、严格校验、原子替换、订阅回调与 slog 级别动态切换）。
  详见 [docs/dynamic-config.md](docs/dynamic-config.md)。
- **国际化**：YAML 文案包、Accept-Language 权重协商、默认/基础语言回退和请求级
  翻译，详见 [docs/i18n.md](docs/i18n.md)。

## 快速开始

```bash
# 安装 CLI（在本仓库目录）
go build -o bin/rapidgo ./cmd/rapidgo

# 创建项目（--framework 指向框架源码目录，生成本地 replace 便于联调）
./bin/rapidgo new myapp --framework .

cd myapp
go mod tidy
go run ./cmd/server
```

默认启动（零外部依赖）：

| 能力 | 地址 |
|---|---|
| 登录（admin / admin123） | `POST /api/v1/login` → Bearer token |
| 用户 CRUD（受 JWT 保护） | http://127.0.0.1:8080/api/v1/users |
| liveness / readiness | http://127.0.0.1:8080/healthz · /readyz |
| Prometheus 指标 | http://127.0.0.1:8080/metrics |
| IM 聊天演示页 | http://127.0.0.1:8080/chat.html |
| OpenAPI / Swagger UI | http://127.0.0.1:8080/openapi.json · /docs |
| gRPC OrderService（含流式） | :9090（`go run ./cmd/grpcclient` 演示） |

生成业务代码：

```bash
rapidgo gen crud Order --fields "title:string,amount:float,remark:text"
rapidgo gen migration add_order_status
rapidgo gen module payment
```

支持的字段类型：`string | text | int | int64 | float | bool | time`。生成的列表接口
默认游标分页，兼容 `page` OFFSET，并支持白名单 `sort` 与文本 `q` 搜索，详见
[CRUD 列表查询](docs/crud.md)。

## 生成工程的目录约定

```
cmd/server/        入口：组件装配（按需增删）
configs/           配置文件
internal/
  handler/         HTTP 处理器（gen crud 生成点）
  model/           GORM 模型（gen crud 生成点）
  router/          路由与中间件装配
  job/             定时任务
  consumer/        MQ 消费者
static/            静态资源（含 IM 聊天演示页）
```

## 框架包结构

```
rapidgo.go            App 生命周期 / Component 抽象
config/               YAML + 环境变量 / Dynamic 文件热更新 / Remote HTTP 配置
admin/                受保护的管理端点（cron / worker / health）
diagnostics/          受保护的 pprof / expvar / 运行时信息
audit/                GORM 审计存储 / 异步批量 Sink / 查询
securityevents/       安全事件异步批量写入 Sink
quota/                小时/天/月用量配额（Redis 原子扣减 + HTTP 中间件）
ratelimit/            内置令牌桶（HTTP/gRPC/IM 限流）
redisx/               内置 RESP2 Redis 客户端（默认；go-redis 可选）
metrics/              内置 Prometheus 文本格式指标
logx/                 slog 封装（console/json、内置文件轮转、组件级、请求上下文）
i18n/                 YAML 文案与请求级国际化
errorsx/              业务错误码 -> HTTP 状态 / gRPC status 映射
auth/                 统一 JWT 身份、Principal 与角色权限策略
validator/            内置结构体标签校验（Bind/BindQuery）
jwt/                  内置 JWT（HS256/384/512、Claims、kid、iss/aud/leeway）
oauth2/               OAuth 2.0 授权码登录（PKCE / state / token 刷新）
captcha/              图形验证码生成、存储与一次性校验
featureflag/          特性开关、用户/租户灰度、文件/Redis 热加载
idgen/                Snowflake / ULID / 随机短 ID
uuid/                 内置 UUID v4/v3（替代 google/uuid 直接依赖）
internal/bcrypt      内置 bcrypt / Blowfish（替代 x/crypto 直接依赖）
internal/hkdf        RFC 5869 HKDF（Web Push）
internal/yaml        内置 YAML 解析（替代 gopkg.in/yaml.v3）
search/               搜索抽象、内存倒排索引、Meilisearch 适配器（分词/BM25/过滤/分页）
imagex/               图片解码限制 / 缩放 / 缩略图 / 裁剪 / 编码
cryptox/              AES-256-GCM 敏感字段加密与密钥轮换
tenancy/              多租户上下文与 GORM 自动隔离插件
push/                 推送抽象与 FCM HTTP v1 实现
webpush/              Web Push：VAPID / RFC 8291 加密 / 浏览器通知
wechat/               微信小程序登录/解密/订阅消息/手机号
wechatpay/            微信支付 API v3 签名/下单/查询/退款/通知验签
alipay/               支付宝 RSA2 签名/下单/查询/退款/通知验签
stripe/               Stripe PaymentIntent / 退款 / Webhook 验签
webhook/              Webhook 入站 HMAC 验签 / 出站签名投递与重试
httpx/                HTTP 组件：路由分组、Ctx 绑定校验、统一响应、路由清单
  client/             下游 JSON Client（超时、重试、OTel）
openapi/              OpenAPI 3.0 文档生成 + Swagger UI
  middleware/         recovery / requestid / accesslog / cors / timeout / ratelimit / jwt / deprecation
circuitbreaker/       三态下游熔断器（半开探测、代际凭证）
bulkhead/             并发隔离与有界等待队列
orm/                  GORM 组件（多驱动、分页、迁移、读写分离、泛型 Repo）
cache/                Redis 组件（KV/JSON、Cache-Aside、分布式锁）
idempotency/          HTTP 幂等存储（memory / Redis）
storage/              对象存储接口与安全本地驱动
uploads/              大文件分片上传 / 断点续传 / Redis 会话 / 清理任务
signature/            开放 API HMAC 请求签名 / 防重放
storage/s3/           S3/MinIO/OSS 兼容驱动（SigV4、预签名、Multipart、列表）
xlsx/                 Excel（XLSX）读写：Workbook/Sheet、样式、导入导出
pdf/                  PDF 生成：嵌入字体 / 图片 / 表格 / 自动分页 / 线条矩形
mailer/               SMTP 邮件通知（文本/HTML、TLS）
sms/                  阿里云/腾讯云短信 / Webhook / 内存发送器
notify/               聊天告警：Slack / Telegram / Discord / 企业微信 / 钉钉
cronx/                定时任务组件
worker/               有界后台任务池（背压、重试、优雅停机）
grpcx/                gRPC 组件 + HTTP→gRPC JSON Gateway
wsx/                  WebSocket 连接中心（房间/心跳/广播）
websocket/            内置 RFC 6455 服务端/客户端帧协议
mq/                   消息总线（memory / kafka / Redis Streams）+ Consumer 组件
outbox/               事务型发件箱（可靠事件、重试、多实例租约）
inbox/                事务型收件箱（数据库唯一消费去重）
im/                   IM 服务层（协议/历史消息/在线状态/跨节点广播）
cmd/rapidgo/          CLI（内置命令树）
internal/cli/          内置 CLI 命令/参数解析
internal/scaffold/    go:embed 工程与代码模板
```

## 配置

`configs/config.yaml` 全量段：`app / http / grpc / log / db / redis / cron / jwt / mq / im`。
环境变量覆盖规则 `RAPIDGO_<段>_<字段>`（列表用逗号分隔）：

```bash
# 切换 MySQL + Kafka
RAPIDGO_DB_DRIVER=mysql \
RAPIDGO_DB_DSN="user:pass@tcp(127.0.0.1:3306)/myapp" \
RAPIDGO_MQ_DRIVER=kafka \
RAPIDGO_MQ_BROKERS="127.0.0.1:9092" \
RAPIDGO_JWT_SECRET="$(openssl rand -hex 32)" \
go run ./cmd/server
```

## 业务代码速写

HTTP 处理器（返回 error 即按统一错误格式响应）：

```go
func (h *UserHandler) Create(c *httpx.Ctx) error {
	var req userReq
	if err := c.Bind(&req); err != nil {   // JSON 解码 + validate 校验
		return err
	}
	u := model.User{Name: req.Name}
	if err := h.db.Create(&u).Error; err != nil {
		return errorsx.Wrap(err, errorsx.CodeDB, "create user failed")
	}
	return c.OK(u)
}
```

定时任务与消费者：

```go
cronServer.Add("cleanup", "0 3 * * *", func(ctx context.Context) error { ... })
mq.NewConsumer(bus, "notice", mq.SubscribeOptions{Topic: "notice"}, HandleNotice, log)
```

IM 客户端协议（WebSocket JSON）：

```jsonc
{"type":"join","room":"lobby"}                       // 进房（服务端回 ack，并 sync 历史）
{"type":"chat","room":"lobby","data":{"content":"hi"}} // 房间消息（服务端回 ack，房间广播 message）
{"type":"chat","to":"bob","data":{"content":"psst"}}   // 私聊：直投+总线定向扇出，离线可经 sync 拉取
{"type":"ping"}                                        // 心跳（presence 续期）
// 服务端下发：message / presence / sync / ack / pong / error / bye
```

横向扩容：IM 各节点订阅 `im.fanout` 总线主题（kafka 无消费组广播位点），
消息经总线扇出、按 nodeID 去重，房间成员分布在多节点时照常收发。

## gRPC 业务服务

```bash
# 工具链（一次性）
brew install protoc
go install google.golang.org/protobuf/cmd/protoc-gen-go@latest
go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@latest
```

框架已默认注册 health 与 reflection；业务服务在 `cmd/server/main.go` 中：

```go
grpcServer.Register(func(gs *grpc.Server) {
	pb.RegisterOrderServiceServer(gs, &orderSvc{})
})
```

## 依赖策略

框架已内化 cron、JWT、validator、WebSocket、限流器、CLI、UUID、指标、日志轮转、
Redis 客户端、bcrypt/HKDF、YAML、TrueType 解析等应用级依赖；GORM、Kafka、gRPC、
OpenTelemetry 与数据库驱动作为基础设施保留。详见 [docs/dependencies.md](docs/dependencies.md)。

## 测试

```bash
go test ./... -race       # 框架全部包（含 IM 双节点、WS、HTTP 端到端单测）
make cover                # 覆盖率报告

# 真实基础设施集成测试（MySQL/Redis/Kafka）
docker compose up -d
make integration          # 环境变量门控，未启动基础设施自动跳过
```

## 版本

v0.4.0（Go >= 1.22）
