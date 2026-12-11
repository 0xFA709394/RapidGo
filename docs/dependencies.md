# 第三方依赖内化清单

目标：把框架自身可维护的应用级第三方框架/基础库吸收到仓库内，减少版本漂移与供应链面。
协议、数据库驱动、加密原语等**基础设施**保持成熟第三方实现，不重复造轮子。

## 已内化

| 原依赖 | 框架内实现 | 说明 |
|---|---|---|
| `robfig/cron/v3` | `cronx` | 5 段 cron、描述符、时区、跳帧与恢复 |
| `golang-jwt/jwt/v5` | `jwt` | HS256/384/512、claims、kid、leeway |
| `go-playground/validator/v10` | `validator` | 结构体标签校验、嵌套、dive、自定义规则 |
| `gorilla/websocket` | `websocket` | RFC 6455 服务端/客户端、分片、掩码、ping/pong |
| `golang.org/x/time/rate` | `ratelimit` | 令牌桶、Inf、Reserve、HTTP/gRPC/IM 复用 |
| `spf13/cobra` / `pflag` | `internal/cli` | 命令树、长选项、必填参数、帮助 |
| `google/uuid` | `uuid` | v4/v3、Parse、Text/SQL 接口 |
| `prometheus/client_golang` | `metrics` | Prometheus text 0.0.4、Counter/Gauge/Histogram |
| `natefinch/lumberjack` | `logx` | 按大小轮转、备份数/保留天数/gzip |
| `redis/go-redis/v9` | `redisx` | RESP2、连接池、ZSet、WATCH/MULTI、Streams；默认驱动，go-redis 可选 |
| `golang.org/x/crypto`（bcrypt/HKDF） | `internal/bcrypt`、`internal/blowfish`、`internal/hkdf` | 保留 BSD 许可证；密码哈希与 Web Push 兼容 |
| `gopkg.in/yaml.v3` | `internal/yaml` | 完整 YAML 解析，保留 MIT/Apache 许可证 |
| `golang.org/x/image`（sfnt） | `pdf/ttf.go` | TrueType 表解析；CFF/OTTO 不支持 |

## 有意保留的基础设施依赖

| 依赖 | 用途 | 保留原因 |
|---|---|---|
| `gorm.io/gorm` + MySQL/Postgres/SQLite 驱动 | ORM 与数据库 | 数据库方言、连接池、迁移、事务语义复杂；重写风险远高于收益 |
| `segmentio/kafka-go` | Kafka 生产/消费组 | Kafka 线协议、协调器、再均衡、压缩/安全协议实现量大 |
| `go.opentelemetry.io/otel` 等 | 链路追踪/OTLP | OpenTelemetry 协议与生态兼容性要求高 |
| `google.golang.org/grpc` / `protobuf` | RPC 与序列化 | 线协议、HTTP/2、代码生成生态；框架只做拦截器/封装 |
| `alicebob/miniredis` | 测试内嵌 Redis | 仅测试依赖，不进入生产二进制 |
| `redis/go-redis/v9`（可选） | `redis.driver=go-redis` | 通过 `redisx` 统一 API 兼容旧部署；默认不使用 |

## 原则

1. 应用级框架、通用工具、协议之外的“胶水”优先内化。
2. 数据库驱动、消息协议、RPC、加密原语、观测协议保持上游实现，通过接口隔离和版本升级管理风险。
3. 内化的第三方源码必须保留 LICENSE/NOTICE，并在 `docs/` 记录来源。
4. 新增依赖需说明为何不能复用现有内部实现或标准库。
5. 每项内化独立提交，并跑 `go build ./...`、`go vet ./...`、`go test ./...`、race 测试与 demo 构建。

## 验证基线

```bash
GOCACHE=/tmp/rapidgo-gocache go build ./...
GOCACHE=/tmp/rapidgo-gocache go vet ./...
GOCACHE=/tmp/rapidgo-gocache go test ./... -count=1
cd demo && GOCACHE=/tmp/rapidgo-gocache go build ./...
```
