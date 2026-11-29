# RapidGo

一套支持多种服务类型（REST API / gRPC / 定时任务 / WebSocket / IM / MQ 消费）的
Golang 快速开发框架：**框架库 + CLI 脚手架 + 模板工程**三件套，约定优于配置，
开箱即可运行（默认 sqlite + 进程内消息总线，零外部依赖）。

## 特性

- **统一 App 生命周期**：一个进程托管多种组件（HTTP/gRPC/cron/IM/MQ 消费者），
  按注册顺序启动、逆序优雅停机，信号（SIGINT/SIGTERM）驱动；HTTP 监听同步建立
  （地址冲突启动即报错）。
- **标准库 HTTP 内核**：基于 Go 1.22+ `net/http` 增强路由（`GET /users/{id}`），
  路由分组 + 中间件链 + 统一响应 `{"code","msg","data"}` + 请求校验。
- **内置中间件**：Recovery、RequestID、AccessLog、CORS、Timeout（竞态安全）、
  RateLimit、JWT、SecurityHeaders。
- **多驱动 ORM**：GORM 封装，sqlite/mysql/postgres 一键切换，启动自动建表，
  慢查询日志、事务助手（`db.Tx`）、请求上下文传播（`db.WithCtx`）。
- **gRPC 组件**：默认 health + reflection，recovery/访问日志/token 鉴权/
  Prometheus 指标/OTel 追踪拦截器。
- **定时任务**：robfig/cron 封装，任务级 recover、防重入、任务超时、
  Redis 分布式锁（多实例单节点执行）。
- **WebSocket / IM**：连接中心（房间、心跳、广播、连接上限）+ 完整 IM 服务层
  （协议、鉴权器接口、用户级上行限流、消息落库与历史同步、Redis/内存在线状态、
  ping 心跳续期、基于 MQ 的跨节点扇出，可横向扩容）。详见 [docs/im.md](docs/im.md)。
- **消息总线**：统一 `Bus` 接口，memory（默认，广播）与 kafka（消费组、writer
  连接复用）两种实现，消费者即组件。
- **可观测性**：Prometheus 指标（HTTP/gRPC/WS，路由模式低基数标签）、
  `/healthz` liveness + `/readyz` readiness 依赖探活聚合、OpenTelemetry 链路追踪
  （OTLP，未启用零开销）、pprof、慢查询/处理器错误分级日志。
  详见 [docs/observability.md](docs/observability.md)。
- **安全**：TLS 支持、SecurityHeaders、生产环境启动强制校验（JWT 密钥、IM 鉴权
  模式、日志级别等违规即拒绝启动）。
- **CLI 脚手架**：`rapidgo new` 生成完整工程，`rapidgo gen crud` 生成实体
  model + handler，自动注册路由并登记 AutoMigrate；`rapidgo gen proto` 执行
  protoc 生成 gRPC 代码。
- **配置系统**：YAML + `RAPIDGO_<段>_<字段>` 环境变量覆盖，敏感信息不进仓库。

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
| gRPC OrderService（含流式） | :9090（`go run ./cmd/grpcclient` 演示） |

生成业务代码：

```bash
rapidgo gen crud Order --fields "title:string,amount:float,remark:text"
rapidgo gen module payment
```

支持的字段类型：`string | text | int | int64 | float | bool | time`。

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
config/               YAML + 环境变量三层配置
logx/                 slog 封装（console/json、组件级、请求上下文）
errorsx/              业务错误码 -> HTTP 状态 / gRPC status 映射
httpx/                HTTP 组件：路由分组、Ctx 绑定校验、统一响应
  middleware/         recovery / requestid / accesslog / cors / timeout / ratelimit / jwt
orm/                  GORM 组件（sqlite/mysql/postgres、分页、AutoMigrate）
cache/                Redis 组件（KV/JSON 助手）
cronx/                定时任务组件
grpcx/                gRPC 组件（health/reflection/拦截器）
wsx/                  WebSocket 连接中心（房间/心跳/广播）
mq/                   消息总线（memory / kafka）+ Consumer 组件
im/                   IM 服务层（协议/历史消息/在线状态/跨节点广播）
cmd/rapidgo/          CLI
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
