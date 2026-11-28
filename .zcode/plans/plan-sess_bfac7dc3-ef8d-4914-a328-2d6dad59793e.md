# RapidGo — 支持 IM 的多类型服务端快速开发框架 v1

## Context
工作目录为空项目，目标是从零搭建一套 Golang 快速开发框架，能快速开发各类服务端应用。已确认决策：
- **形态**：框架库 + `rapidgo` CLI 脚手架 + 模板工程（三者齐备）
- **HTTP 内核**：标准库 `net/http`（Go 1.22+ 增强路由 `GET /users/{id}`），不引 Gin
- **ORM**：GORM；**v1 服务类型**：REST API、定时任务、gRPC、WebSocket + MQ 消费、**IM**（用户追加）
- 网络可用（proxy.golang.org 已验证），可用第三方库

## 总体设计
单 module 框架 `github.com/rapidgo/rapidgo` + CLI（嵌入模板）+ 由 CLI 生成的独立 demo 工程（go.mod 用 `replace => ../` 本地联调，发布后去掉）。

**核心抽象**：统一 App 生命周期托管多组件（Component：Name/Start/Stop），一个进程可同时跑 HTTP、gRPC、cron、WS/IM、MQ 消费者；信号触发的优雅退出。**默认可运行**原则：默认驱动为 sqlite + 内存 MQ 总线（零外部依赖即可跑），mysql/redis/kafka 通过配置切换。

## 框架目录（module 根 = /Users/ak/Documents/Works/RapidGo）
```
go.mod (go 1.22)
rapidgo.go            # App/Component/生命周期/信号处理
config/               # YAML + RAPIDGO_ 环境变量覆盖；app/http/grpc/log/orm/redis/cron/jwt/mq/im 分段
logx/                 # slog 封装：console/json、组件级 logger、request-id 字段
errorsx/              # 业务错误码（{code,msg,data} 响应）、->HTTP 状态与 gRPC status 映射
httpx/                # Server 组件 + Router（Group/中间件链/ServeMux）+ Ctx(BindJSON+validator、Param/Query、统一 JSON 响应)
  middleware/         # recovery、request-id、access log、CORS、timeout、JWT、rate(x/time/rate)
orm/                  # GORM 组件：mysql/postgres/sqlite(纯Go glebarez) 驱动、分页/AutoMigrate 助手
cache/                # go-redis 组件 + JSON/TTL 助手
cronx/                # robfig/cron v3 组件：注册/恢复/日志包装
grpcx/                # gRPC 组件：默认注册 health+reflection、拦截器(recovery/log/timeout/auth)
wsx/                  # WebSocket Hub：连接注册、房间、心跳 ping/pong、广播/单发（gorilla/websocket）
mq/                   # Bus 接口(Publish/Subscribe/Consumer) + kafka(segmentio/kafka-go) 与 memory 两种实现
im/                   # IM 层：JSON 消息协议(join/leave/chat/ack/presence/sync)、基于 wsx+mq 跨节点房间广播、消息落库(MessageStore, GORM 默认实现)、Redis/内存 presence、离线同步
cmd/rapidgo/          # cobra CLI：new / gen crud / gen module / run / version
internal/scaffold/    # go:embed 工程模板 + crud/module 代码模板
README.md             # 架构说明 + Quick Start（中文）
```

## 模板/demo 工程（CLI `rapidgo new` 产物，demo/ 为验证用实例）
```
cmd/server/main.go   # 组装全部组件（默认 sqlite+memory bus，开箱即跑）
configs/config.yaml
internal/{model,repo,service,handler,router,job,mq}/   # 约定式分层
static/chat.html     # 原生 WebSocket 聊天页（IM 手工/浏览器验证用）
Dockerfile / Makefile / README.md
```
CLI：`rapidgo new <name> [--framework <path>] [--module <path>]`；`rapidgo gen crud <Name> --table --fields "name:string,age:int"` 生成 model/repo/service/handler 并写入路由注册；`rapidgo gen module <name>` 生成业务模块骨架。

## 实施阶段
1. **地基**：go.mod、config、logx、errorsx、App 生命周期 + 单测
2. **REST 基座**：httpx（路由/Ctx/中间件）、orm、cache + 单测
3. **扩展类型**：cronx、grpcx、wsx、mq(kafka+memory)、im + 单测
4. **CLI 与模板**：scaffold 模板、new/gen 命令
5. **demo 与端到端验证** + README

关键依赖：gorm+glebarez/sqlite、go-redis/v9、robfig/cron/v3、gorilla/websocket、segmentio/kafka-go、golang-jwt/v5、go-playground/validator、slog(标准库)、cobra、yaml.v3。gRPC demo 优先用 protoc 生成 proto；若本机无 protoc 则 demo 以 health+reflection 验证，proto 生成流程写入文档（CLI 提供检查提示）。

## 验证
- 框架：`go build ./... && go vet ./... && go test ./... -race`
- e2e：`rapidgo new demo` → `go build` → 启动 → `curl /healthz`、CRUD `/api/v1/users` 增删改查、浏览器打开 `static/chat.html` 验证 IM 收发、cron tick 日志、gRPC health 检查、memory bus 消费日志；MQ 消费者在内存总线与 Kafka 两种实现下均有测试覆盖（Kafka 集成本地无 broker 则以接口级测试为准并文档说明）。