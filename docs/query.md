# 列表排序、过滤与搜索

`orm.OrderBy`、`orm.Filters` 和 `orm.Search` 为 Repo 提供安全的通用 ListCondition，
避免 Handler 把客户端排序字段或搜索表达式直接拼入 SQL。

## 白名单排序

```go
sortCondition, err := orm.OrderBy(c.Query("sort"), orm.SortFields{
    "name":       "name",
    "created_at": "created_at",
    "amount":     "amount",
})
if err != nil {
    return err
}
```

支持 `name,-created_at`，`-` 表示 DESC，最多 3 个排序键，重复字段自动去重。
不在白名单、字段映射包含非法字符或表达式损坏时返回 CodeValidation。
`Repo.List` 会追加 `id DESC`，为主排序值相同的记录提供稳定次序。

## 精确过滤

```go
filterCondition, err := orm.Filters(url.Values{
    "status": []string{c.Query("status")},
    "tenant_id": []string{tenantID},
}, map[string]string{
    "status":    "status",
    "tenant_id": "tenant_id",
})
```

字段值始终通过 SQL 参数传递，字段名必须满足白名单和安全标识符规则。同名多值取
第一个，条件按字段名排序以保证 SQL 稳定。Filters 会拒绝未知字段；page、size、sort、
q 等控制参数应像示例一样单独构造过滤 Values，不要直接把完整 URL Query 全部传入。

## 多列模糊搜索

```go
searchCondition, err := orm.Search([]string{"name", "email"}, c.Query("q"))
if err != nil {
    return err
}

list, total, err := repo.List(ctx, page, size,
    filterCondition, searchCondition, sortCondition)
```

Search 对多个列生成带括号的 OR LIKE，避免与其他 AND 条件混淆。用户输入中的 `%`、
`_` 和反斜杠通过 EscapeLike 按字面匹配，不会被当成通配符。空搜索值不加条件；大小写
行为由数据库及列 collation 决定，需要统一大小写时应使用数据库对应函数和索引策略。

这些工具防止 SQL 拼接注入，但不负责权限。tenant_id、owner_id 等条件必须由服务端
根据认证主体设置，不能信任客户端传入。复杂全文检索、模糊排名和大型搜索应使用专用
搜索引擎，而不是扩大 LIKE '%value%' 的全表扫描。

## 条件单查与存在判断

`Repo.First` 与列表共用 `ListCondition`，适合邮箱、外部 ID、UUID 等业务键查询：

```go
user, err := repo.First(ctx,
    func(q *gorm.DB) *gorm.DB { return q.Where("email = ?", email) },
    func(q *gorm.DB) *gorm.DB { return q.Where("tenant_id = ?", tenantID) },
)
if errors.Is(err, orm.ErrNotFound) {
    // 没有匹配记录。
}
```

多个条件按顺序组合，默认按主键升序取第一条；没有记录统一返回 ErrNotFound，其他数据库
错误返回 CodeDB。`Repo.Exists(ctx, conds...)` 使用 SELECT 1 LIMIT 1 判断存在性，只返回
布尔值和数据库错误，不把“不存在”当作异常。两者默认遵循 GORM 软删除过滤，复杂条件
和权限约束仍应通过 ListCondition 显式传入。

## 泛型 Repo 事务

`Repo.Tx` 为同一模型的多步操作提供事务作用域，闭包收到的 `txRepo` 自动复用事务连接：

```go
err := repo.Tx(ctx, func(txRepo *orm.Repo[model.User]) error {
    user := &model.User{Name: "alice", Email: "a@example.com"}
    if err := txRepo.Create(ctx, user); err != nil {
        return err
    }
    return txRepo.Update(ctx, user.ID, map[string]any{"status": "active"})
})
```

闭包返回 nil 时提交，返回业务 error 或发生 panic 时回滚；业务错误与 panic 原样透传，
不会额外包装成 CodeDB。闭包内必须使用传入的 txRepo，不要继续使用外层 repo，否则对应
操作不参与事务。跨模型操作可使用 `txRepo.Q(ctx)` 创建其他模型 Repo，或直接使用
`orm.DB.Tx` 获取共享的 `*gorm.DB`。

## 事务批量创建与删除

`Repo.CreateBatch` 在单个事务中创建多条记录，避免循环逐条 SQL：

```go
users := []*model.User{{Name: "alice"}, {Name: "bob"}}
if err := repo.CreateBatch(ctx, users); err != nil {
    return err // 任一项失败，整批回滚。
}
```

`Repo.DeleteByIDs` 在事务中按主键批量删除：

```go
if err := repo.DeleteByIDs(ctx, []uint{1, 2, 3}); err != nil {
    return err
}
```

重复 ID 自动去重，任何目标不存在都会回滚并返回 ErrNotFound；GORM 软删除语义保持
不变。空切片直接成功，不开启额外事务。

批量大小应结合驱动参数上限和 max_allowed_packet 控制。数千到数百万条导入应分批、
控制事务时长并使用专用导入流程，不要构造超大单批 SQL。

## 软删除恢复

包含 `gorm.DeletedAt` 或 `orm.Timestamps` 的模型可使用 `Repo.Restore(ctx, id)` 恢复：

```go
if err := repo.Restore(ctx, id); errors.Is(err, orm.ErrNotFound) {
    // ID 不存在，或记录当前未处于软删除状态。
}
```

Restore 使用 Unscoped 查询，并显式限定 deleted_at IS NOT NULL，因此在 SQLite、MySQL
和 PostgreSQL 上重复恢复都返回 ErrNotFound，不受数据库“匹配行数/变化行数”差异影响。
恢复成功后普通 GetByID、First 和 List 会重新看到记录。模型没有软删除字段时返回 CodeDB。

软删除记录仍占用数据库唯一索引，恢复可能与其他记录冲突；业务应使用合适的部分唯一
索引或冲突处理策略。Restore 只处理单行状态，关联记录需要在同一事务中显式恢复。

## 受控 Upsert

`Repo.Upsert` 使用数据库唯一约束执行“存在则更新、不存在则插入”，由 GORM 生成对应
MySQL、PostgreSQL 或 SQLite 方言：

```go
user := &model.User{Email: "a@example.com", Name: "alice", Status: "active"}
err := repo.Upsert(ctx, user, []string{"email"}, []string{"name", "status"})
```

第一个列列表指定唯一约束的冲突目标，第二个列表明确允许冲突后更新的字段。上例发生
邮箱冲突时只修改 name 和 status，不会覆盖整行。两组列均不能为空或包含空白项，模型
不能为 nil，参数错误返回 CodeValidation。

多条初始化、同步或导入数据使用 UpsertBatch：

```go
users := []*model.User{
    {Email: "a@example.com", Name: "alice"},
    {Email: "b@example.com", Name: "bob"},
}
err := repo.UpsertBatch(ctx, users, []string{"email"}, []string{"name"})
```

UpsertBatch 在单个事务中执行，任一项失败整批回滚；空切片直接成功，nil 元素在写入前
返回 CodeValidation。批量大小仍应结合数据库参数上限控制，超大数据集应分批提交。

冲突列必须有匹配的数据库 UNIQUE 索引或主键，框架不会自动创建。列列表应由服务端固定
或通过业务白名单生成，不能直接信任客户端输入。冲突更新后的主键回填行为因数据库和
驱动而异，需要读取最终记录时应按业务唯一键另行查询。若只需忽略冲突而不更新，可在
`Q(ctx)` 上使用 GORM `clause.OnConflict{DoNothing: true}`。

## 原子计数与库存增减

`Repo.AddToColumn` 在数据库内执行 `column = column + ?`，避免先查后改造成并发覆盖：

```go
err := repo.AddToColumn(ctx, productID, "stock", -1) // 扣减库存。
err = repo.AddToColumn(ctx, articleID, "views", 1)   // 增加计数。
```

delta 可为正数或负数但不能为零，列名只允许安全标识符且应由服务端固定或白名单选择，
目标不存在返回 ErrNotFound。字段和值不会拼接用户输入，列名通过校验，delta 始终参数绑定。

AddToColumn 不自动限制库存或余额下限。需要保证扣减后不为负数时使用 SubtractColumn：

```go
err := repo.SubtractColumn(ctx, productID, "stock", quantity)
switch {
case errors.Is(err, orm.ErrInsufficientAmount):
    // 库存不足，条件 UPDATE 未执行，原值不变。
case errors.Is(err, orm.ErrNotFound):
    // 商品不存在。
}
```

SubtractColumn 的 WHERE 同时匹配 id 和 `column >= amount`，在数据库内原子执行
`column = column - amount`，amount 必须为正数。余额不足返回 ErrInsufficientAmount，
记录不存在返回 ErrNotFound，不会把这两种情况混淆。列名同样只允许安全标识符。

最终余额需要立即返回时，应在事务中重新读取；涉及多行转账仍必须整体放在事务里。
数据库 CHECK 约束仍建议作为最后一道数据完整性防线。

## 乐观锁并发更新

为经常并发修改的模型增加 Version 字段：

```go
type Order struct {
    ID      uint `gorm:"primaryKey"`
    Status  string
    Version uint64 `gorm:"not null;default:0"`
}
```

读取当前记录后用当前 Version 更新：

```go
order, _ := repo.GetByID(ctx, id)
err := repo.UpdateVersion(ctx, id, order.Version, map[string]any{
    "status": "paid",
})
switch {
case errors.Is(err, orm.ErrVersionConflict):
    // 记录已被其他请求修改，重新读取后合并或提示用户重试。
case errors.Is(err, orm.ErrNotFound):
    // 记录不存在。
}
```

UpdateVersion 的 WHERE 同时匹配 id 和 expected Version，只有匹配才更新，并自动将
Version+1。存在但版本不匹配返回 ErrVersionConflict，主键不存在返回 ErrNotFound。
空 patch 返回 CodeBadRequest，patch 会复制且强制覆盖 version，避免调用方伪造版本或
被修改原 map。

乐观锁只解决同一行并发覆盖，不替代事务。订单金额、库存等多字段/多表一致性仍应
在事务中处理；冲突后不要盲目循环重试，应按业务规则合并或回退。
