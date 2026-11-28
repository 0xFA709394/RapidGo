# demo

基于 [RapidGo](https://github.com/rapidgo/rapidgo) 框架的服务端应用。

## 运行

```bash
make run          # 或 go run ./cmd/server
```

默认零外部依赖即可启动（sqlite + 内存消息总线）：

- REST API: http://127.0.0.1:8080/api/v1/users
- 探活: http://127.0.0.1:8080/healthz
- IM 聊天演示: http://127.0.0.1:8080/chat.html （开两个标签页、不同昵称互聊）

## 常用命令

```bash
rapidgo gen crud Order --fields "title:string,amount:float"   # 生成实体 CRUD
rapidgo gen module payment                                     # 生成业务模块骨架
rapidgo run                                                    # 启动服务
```

## 配置

配置文件 `configs/config.yaml`，环境变量覆盖规则 `RAPIDGO_<段>_<字段>`：

```bash
RAPIDGO_DB_DRIVER=mysql RAPIDGO_DB_DSN="user:pass@tcp(127.0.0.1:3306)/demo" go run ./cmd/server
RAPIDGO_MQ_DRIVER=kafka RAPIDGO_MQ_BROKERS="127.0.0.1:9092" go run ./cmd/server
```

## 目录约定

```
cmd/server/        入口：组件装配
configs/           配置文件
internal/
  handler/         HTTP 处理器
  model/           GORM 模型
  router/          路由与中间件装配
  job/             定时任务
  consumer/        MQ 消费者
static/            静态资源
```
