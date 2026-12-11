# 数据库连接池与可用性

`config.DB` 控制 GORM 底层 `database/sql` 连接池。框架默认值面向一般 Web 服务：

```yaml
db:
  enabled: true
  driver: sqlite          # sqlite | mysql | postgres
  dsn: "./data/app.db"
  max_open_conns: 20
  max_idle_conns: 5
  conn_max_lifetime: 30m  # 防止长期连接被网络设备/数据库回收后继续复用
  conn_max_idle_time: 5m  # 回收空闲连接，降低数据库连接占用
  auto_migrate: true
  slow_query_threshold: 200ms
```

- `max_open_conns`：同时打开的连接上限；
- `max_idle_conns`：保留的空闲连接数；
- `conn_max_lifetime`：连接最长存活时间；
- `conn_max_idle_time`：连接最长空闲时间；
- 所有池参数不能为负数；0 表示交给驱动默认（`max_open_conns` 等为 0 时框架不显式设置）。

## 健康检查

`orm.DB` 实现 `health.Checker`：`PingContext` 带 3s 超时，接入 `/readyz` 后数据库不可用
会返回 503，配合 HTTP 负载均衡摘流。

## 连接池指标

```go
db.WithMetrics(metrics.New(cfg.App.Name))
```

`Start` 后每 15 秒采集 `sql.DBStats`，输出：

```text
app_db_open_connections 10
app_db_in_use_connections 3
app_db_idle_connections 7
app_db_wait_count_total 0
app_db_wait_duration_seconds_total 0
app_db_queries_total{result="ok"} 1000
app_db_queries_total{result="not_found"} 2
app_db_queries_total{result="error"} 0
app_db_query_duration_seconds_count 1002
app_db_slow_queries_total 3
app_db_errors_total{kind="duplicate"} 1
app_db_errors_total{kind="foreign_key"} 0
app_db_errors_total{kind="timeout"} 0
```

- `wait_count` / `wait_duration` 是累计值；
- 持续等待说明连接池过小或查询过慢；
- 查询指标由 GORM 日志桥接，覆盖所有 SQL；慢查询按 `slow_query_threshold` 计数；
- 错误按 `not_found`/`duplicate`/`foreign_key`/`invalid_data`/`timeout`/`canceled`/`other` 分类；
- 指标在 `Stop` 时停止采集；
- `db.CollectMetrics()` 可立即刷新一次（测试/手动采集）。

## 错误翻译

GORM 开启 `TranslateError`，唯一键/外键等错误可稳定判断：

```go
if errors.Is(err, gorm.ErrDuplicatedKey) {
    return errorsx.New(errorsx.CodeConflict, "duplicate")
}
if errors.Is(err, gorm.ErrForeignKeyViolated) {
    return errorsx.New(errorsx.CodeBadRequest, "referenced row missing")
}
```

不同数据库驱动都会翻译为 GORM 错误，业务层不必匹配数据库方言字符串。

## 建议

- MySQL/Postgres 的 `max_open_conns` 应小于数据库 `max_connections` 按实例数分摊；
- 连接寿命应短于数据库/代理的空闲超时；
- 慢查询阈值用于日志告警，不替代数据库侧慢查询日志；
- 读写分离、事务和迁移细节见 `orm` 包与项目 `cmd/migrate`。
