# 多租户数据隔离

`tenancy` 提供租户上下文与 GORM 自动隔离插件：注册租户表后，查询、更新、删除会自动
追加 `tenant_id` 条件，创建会自动写入当前租户；上下文缺少租户时直接报错，避免漏加
条件导致跨租户数据泄露。

## 初始化

```go
db, err := orm.Open(cfg.DB, logger)
// 先完成迁移，再注册插件
plugin, err := tenancy.NewPlugin("tenant_id", "orders", "users", "invoices")
if err != nil {
    log.Fatal(err)
}
if err := db.Use(plugin); err != nil {
    log.Fatal(err)
}
```

- 列名必须是合法 SQL 标识符（默认 `tenant_id`）；
- 表名是数据库实际表名（GORM `TableName()` 或命名策略结果）；
- 只需注册需要隔离的表；配置表、字典表等不要注册。

## 请求链路

```go
r.Use(
    middleware.JWT(secret),          // 认证，写入 auth.Principal
    tenancy.Middleware(),            // 把 Principal.TenantID 注入请求 context
    middleware.RequireTenant(),      // 可选：强制要求租户，否则 403
)
```

`tenancy.Middleware` 只做注入，不拒绝无租户请求；需要强制时叠加
`httpx/middleware.RequireTenant`。

业务代码：

```go
db.WithContext(c.R.Context()).Find(&orders) // 自动 WHERE tenant_id = 当前租户
```

后台任务/系统管理如果需要跨租户操作，显式使用系统上下文：

```go
ctx := tenancy.WithSystem(ctx)
db.WithContext(ctx).Find(&orders) // 不追加租户条件
```

系统上下文仅用于可信运维代码，不能由普通请求进入。

## 自动行为

| 操作 | 行为 |
|---|---|
| `Create` | 自动写入当前租户；显式传入其他租户会被覆盖 |
| `Query` / `First` / `Count` | 自动追加 `WHERE 表.tenant_id = 当前租户` |
| `Update` / `Updates` | 自动追加租户条件，并强制租户列保持当前值 |
| `Delete` | 自动追加租户条件 |
| 未注册表 | 不受影响 |
| 上下文无租户 | 返回 `tenancy.ErrTenantRequired` |
| 模型无租户列 | 创建时返回 `ErrMissingTenantField` |

更新时即使显式写 `Update("tenant_id", "other")` 也不会把记录迁到其他租户；
需要迁移租户请用系统上下文并配合审计。

## 模型与索引建议

```go
type Order struct {
    ID       uint   `gorm:"primaryKey"`
    TenantID string `gorm:"column:tenant_id;index;not null"`
    OrderNo  string `gorm:"not null"`
    Amount   int64
}

func (Order) TableName() string { return "orders" }
```

- 租户列应建索引，常与业务唯一键组成联合唯一索引，如 `(tenant_id, order_no)`；
- 外键/关联查询也要带租户条件，关联表若需要隔离请分别注册；
- 不要把租户 ID 直接信任前端参数，始终以认证主体为准；
- 返回给前端的 ID 仍建议做业务权限校验，插件不是完整授权系统。

## 边界

插件通过 GORM 回调工作，以下场景不会被自动改写，需要手工处理：

- 原生 SQL：`db.Raw` / `db.Exec`；
- 把租户表作为 `Joins` 的从表；
- 数据库迁移、DDL；
- 跨租户聚合/报表（应显式使用系统上下文并限制入口）；
- 非 GORM 的数据访问（Redis、搜索引擎等）需自行按租户隔离。

这些场景必须显式写入租户条件，并配合代码审查/测试。多租户隔离是数据安全边界，
建议对“查询未带租户条件”建立静态检查或集成测试。

## 测试建议

- 用两个租户分别创建数据，断言互相不可见；
- 断言跨租户 `Update`/`Delete` 影响 0 行；
- 断言无租户上下文时直接报错；
- 断言系统上下文可跨租户，但仅限内部代码路径；
- 覆盖 `Raw`/`Joins` 等插件不处理的路径，确保业务层自行补条件。
