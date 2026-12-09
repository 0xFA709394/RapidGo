# 偏移与游标分页

RapidGo 提供两种列表分页：后台管理常用 `Repo.List` 偏移分页，大数据流和移动端
feed 推荐 `Repo.ListCursor` 游标分页。

## 偏移分页

```go
list, total, err := repo.List(ctx, page, size,
    func(q *gorm.DB) *gorm.DB {
        return q.Where("status = ?", status)
    })
return c.PageOK(list, total)
```

偏移分页返回 total，适合需要“第 N 页 / 共 M 条”的管理后台。页码越大，数据库跳过
OFFSET 行的成本通常越高；数据频繁插入时，页与页之间也更容易出现重复或遗漏。

## 游标分页

```go
func (h *Handler) List(c *httpx.Ctx) error {
    result, err := h.repo.ListCursor(c.R.Context(), c.Query("cursor"), 20,
        func(q *gorm.DB) *gorm.DB {
            return q.Where("tenant_id = ?", tenantID)
        })
    if err != nil {
        return err
    }
    return c.OK(result)
}
```

响应示例：

```json
{
  "code": 0,
  "msg": "ok",
  "data": {
    "list": [],
    "next_cursor": "v1.NTg",
    "has_more": true
  }
}
```

首次请求 cursor 为空，后续原样传入 `next_cursor`。查询按 `id DESC` 排序，下一页使用
`id < cursor` 定位，不需要扫描并跳过之前的记录。每页读取 `size+1` 条判断是否还有
下一页；末页或恰好整页时 `has_more=false` 且 next_cursor 为空。

当前实现要求模型包含无符号整数 `ID` 主键，size 默认 20、最大 100。游标带 `v1.` 版本
前缀，非法、损坏或零 ID 游标返回 CodeValidation。它是编码而非签名，不能依赖游标隐藏
记录 ID 或做权限控制；租户和所有者过滤仍必须通过 ListCondition 应用。

## 一致性注意事项

- 翻页期间保持相同过滤条件，否则游标语义不成立。
- 新增记录的 ID 大于当前游标，不会插入当前后续页，通常可提供稳定 feed。
- 删除或更新过滤字段仍可能改变剩余记录数量，游标分页不承诺快照隔离。
- 游标分页不执行 COUNT，因此没有 total；需要总数时应单独统计并接受其成本。
- 非数值主键、复合排序或按时间排序需要专用游标，应包含完整排序键和方向，不能只复用 ID。
