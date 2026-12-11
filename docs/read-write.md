# 数据库读写分离

`orm.ReadWrite` 是 GORM 插件：查询/Row 回调按轮询路由到只读副本，写操作与事务
始终使用主库。适合读多写少、可接受副本延迟的业务。

## 初始化

```go
primary, err := orm.Open(cfg.DB, logger)
replica1, err := orm.Open(replicaCfg1, logger)
replica2, err := orm.Open(replicaCfg2, logger)

rw, err := orm.NewReadWrite(primary.DB, replica1.DB, replica2.DB)
if err != nil {
    log.Fatal(err)
}
if err := primary.Use(rw); err != nil {
    log.Fatal(err)
}
```

- 副本和主库使用同一 schema/迁移版本；
- 副本配置建议只读账号，防止代码误写；
- 副本可以为空，此时等价于只使用主库；
- `primary.Use` 要在业务查询开始前完成。

## 路由规则

| 操作 | 目标 |
|---|---|
| `Find` / `First` / `Count` / `Pluck` / `Scan` / `Rows` | 副本（轮询） |
| `Create` / `Update` / `Delete` / `Exec` | 主库 |
| `Transaction` / `Begin` 内查询 | 主库 |
| `db.Raw` | 走调用方选择的连接（不自动路由） |

复制延迟意味着刚写入的数据可能读不到。写后立即读、支付回调等强一致路径使用：

```go
ctx := orm.WithPrimary(c.R.Context())
db.WithContext(ctx).First(&order, id)
```

`orm.IsPrimary(ctx)` 可用于观测/日志。

## 健康检查

```go
if err := rw.Ping(ctx); err != nil {
    // readiness 失败
}
```

`Ping` 依次检查主库和全部副本；readiness 聚合可注册为 health checker：

```go
reg := health.New()
reg.Register("db", health.CheckerFunc(func(ctx context.Context) error {
    return rw.Ping(ctx)
}))
```

## 一致性与故障

- 插件不做副本故障转移：副本查询失败会返回错误，由业务/熔断/重试策略决定；
- 轮询不感知副本延迟与负载，生产可结合只读代理或自行实现 `route` 策略；
- `Raw`、`Exec`、部分关联/预加载路径不保证自动路由，涉及强一致或副本未覆盖的
  表时显式使用主库；
- 事务内所有语句使用主库，不要跨事务混用副本结果做状态推进；
- 副本延迟监控与主从复制状态应纳入可观测性。

## 测试建议

- 主库与副本分别插入不同标记数据，断言普通查询命中副本、写操作落到主库；
- 断言事务内查询使用主库；
- 断言 `WithPrimary` 覆盖路由；
- 覆盖 `Rows`/`Count`/`Table` 查询；
- 副本延迟场景用 `WithPrimary` 做写后读测试。
