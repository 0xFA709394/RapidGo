# CRUD 生成器列表查询

`rapidgo gen crud` 生成的列表接口现在同时支持游标分页、兼容 OFFSET 分页、白名单
排序和文本字段搜索，不再只有固定的 page/size 查询。

## 默认游标分页

```bash
curl '/api/v1/orders?size=20'
curl '/api/v1/orders?size=20&cursor=v1.NTg'
```

默认按 `id DESC` 返回 `list/next_cursor/has_more`。游标模式只允许默认 `-id` 排序；
请求其他 sort 会返回 CodeValidation，避免自定义排序与 ID 游标语义冲突。

## 兼容 OFFSET 分页

显式携带 page 时保留原有响应格式（list + total）：

```bash
curl '/api/v1/orders?page=1&size=20&sort=-created_at'
```

sort 支持白名单中的模型字段及 id、created_at，逗号多字段排序，前缀 `-` 为 DESC：
`sort=amount,-created_at`。未知字段返回 CodeValidation。

## 文本搜索

字符串字段会自动加入搜索白名单：

```bash
curl '/api/v1/orders?q=invoice&page=1'
curl '/api/v1/orders?q=invoice&size=20'
```

q 使用 `orm.Search` 转义 `%`、`_` 和反斜杠，并可与两种分页组合。只含数值、布尔和
时间字段的模型不会生成文本搜索代码。字段过滤、租户条件和权限仍应由业务 Handler
通过 ListCondition 添加，不能直接信任客户端 tenant_id。

生成器保持原路由和 CRUD 行为，老客户端可继续使用 page；新客户端建议默认 cursor，
尤其是订单、消息等持续增长的数据集。
