# Changelog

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
