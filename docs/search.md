# 搜索

`search` 定义与后端无关的 `Index` 接口，并内置 `MemoryIndex` 倒排索引：
支持中英文分词、BM25 相关性排序、字段过滤、多字段排序与分页。
小数据量、单实例或测试可直接使用内存实现；大数据量/多实例可对接 Elasticsearch、
Meilisearch、OpenSearch 等，实现同一 `Index` 接口替换即可。

## 建索引

```go
idx := search.NewMemory()

docs := []search.Document{
    {
        ID: "order-1",
        Fields: map[string]any{
            "title":    "订单查询",
            "body":     "根据订单号查询订单状态",
            "status":   "paid",
            "amount":   99.5,
            "tenant":   "tenant-a",
            "created":  time.Now(),
            "tags":     []string{"urgent", "vip"},
        },
    },
}
if err := idx.Upsert(ctx, docs...); err != nil { ... }
```

- `ID` 必填、去空白后 1-256 字节；同一 ID 再次 Upsert 会覆盖旧文档并清理旧倒排。
- 字符串与字符串切片字段参与全文索引；数字、布尔、时间等用于过滤/排序。
- 字段名不能为空。

## 搜索

```go
res, err := idx.Search(ctx, search.Query{
    Text:     "订单 查询",
    Fields:   []string{"title", "body"}, // 为空表示全部字段
    Filters: []search.Filter{
        {Field: "tenant", Op: search.FilterEQ, Value: "tenant-a"},
        {Field: "amount", Op: search.FilterGTE, Value: 50},
    },
    Sort: []search.SortField{{Field: "created", Desc: true}},
    Page: 1,
    Size: 20,
})
```

`res` 包含 `Hits`（ID、Score、Fields 副本）、`Total`、`Page`、`Size`、`Took`。

### 查询语义

- `Operator`：默认 `and`（所有词都必须命中）；`or` 表示任一命中。
- 文本为空时返回全部文档（仍应用过滤与排序），分数为 0。
- 默认按 BM25 分数降序；显式 `Sort` 按字段排序，字段相等时按 ID 升序保证稳定。
- `Page` 默认 1，`Size` 默认 20、上限 200。
- `Fields` 为空时在所有字段上检索。

### 过滤操作符

| Op | 说明 |
|---|---|
| `eq` / `ne` | 相等/不等；数字跨类型比较，时间按时刻比较 |
| `in` | 值在切片中（`[]string` / `[]any` / 其他切片） |
| `gt` / `gte` / `lt` / `lte` | 数字、字符串或时间比较 |
| `prefix` | 字符串前缀；字段为字符串切片时任一元素匹配 |
| `exists` | 字段是否存在；`Value` 为 `false` 时匹配缺失字段 |

缺失字段对除 `exists` 外的过滤器一律不匹配。

## 分词与相关性

- 拉丁字母/数字按连续片段转小写作为词元；
- CJK（汉字、假名、谚文）连续片段会生成单字 + 相邻二元组，例如“订单号” →
  `订`、`订单`、`单`、`单号`、`号`；
- 评分使用 BM25（k1=1.2，b=0.75），按文档长度归一化；
- 没有词典分词/停用词/同义词/拼音，中文长词建议配合二元组或接入专用搜索服务。

## 更新与删除

```go
idx.Upsert(ctx, changedDocs...) // 覆盖
idx.Delete(ctx, "order-1", "order-2")
idx.Len()
idx.Clear()
```

`MemoryIndex` 是并发安全的，读多写少场景可长期使用；每次 Upsert/Delete 会更新倒排，
内存占用约为原文的 2-4 倍（取决于词元数量与字段数）。

## 生产建议

- 内存索引不持久化，重启后需从数据库/消息重建；大数据量优先外部搜索引擎。
- 搜索结果必须继续做权限/租户过滤，或把租户作为强制 Filter；不要把索引当成权限边界。
- 索引中避免存放密码、完整证件号等敏感字段；搜索摘要返回前做脱敏。
- 高写入场景建议异步批量 Upsert，并与数据库事务/Outbox 配合保证最终一致。
- 需要高亮、拼写纠错、聚合 facet、向量检索时，实现 `Index` 接口接入专用引擎。

## Meilisearch 适配器

`search.NewMeilisearch` 实现同一 `Index` 接口，适合需要持久化、高亮、拼写纠错或大数据量
的场景：

```go
idx, err := search.NewMeilisearch(search.MeilisearchConfig{
    Host:       "http://127.0.0.1:7700",
    APIKey:     os.Getenv("MEILI_MASTER_KEY"),
    Index:      "products",
    PrimaryKey: "id",
    WaitTimeout: 10 * time.Second,
})
if err != nil {
    return err
}
if err := idx.Upsert(ctx, search.Document{
    ID: "p1",
    Fields: map[string]any{"name": "Phone", "price": 10, "category": "electronics"},
}); err != nil {
    return err
}
result, err := idx.Search(ctx, search.Query{Text: "phone", Filters: []search.Filter{
    {Field: "category", Op: search.FilterEQ, Value: "electronics"},
}})
```

需要在 Meilisearch 中把参与过滤/排序的属性配置为 filterable/sortable；Adapter 不会自动
改索引设置。字段名直接映射为 Meilisearch 文档属性。

- `Upsert` 使用 documents API，默认等待异步任务成功；`NoWait` 可关闭等待；
- `Delete` 使用 delete-batch，同样等待任务；
- 搜索文本、字段限制（`attributesToSearchOn`）、排序、过滤、分页映射到 Meilisearch；
- 支持 eq/ne/gt/gte/lt/lte/in/prefix/exists 过滤；
- 命中分数读取 `_rankingScore`，需要 Meilisearch 支持 `showRankingScore`；
- `Len()` 读取 `/stats` 的 `numberOfDocuments`，失败时返回上次已知值；
- API Key 通过 Bearer Header 发送，生产必须使用 HTTPS/受限 Key。

语义差异：

- Meilisearch 的匹配策略由引擎控制，`Query.Operator` 不直接映射为布尔 OR；
  需要严格 AND/OR 时使用过滤条件或在业务层拆分查询；
- 中文分词/同义词/拼音以 Meilisearch 配置为准，与内存索引的二元组分词不同；
- `prefix` 使用 `STARTS WITH`，要求字段可过滤；
- 索引更新是异步的；默认等待任务适合测试/强一致场景，高吞吐写入可 `NoWait` 并接受
  最终一致。

多实例可共享同一 Meilisearch 索引；写入仍建议经 Outbox/异步任务，避免业务事务与
索引更新不一致。
