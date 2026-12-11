# Excel（XLSX）读写

`xlsx` 包提供零第三方依赖的 XLSX 构建与读取，适合后台报表导出、批量导入、
数据迁移和运营对账。写出的文件兼容 Excel、WPS、LibreOffice 与 OpenPyXL。

## 导出

```go
wb := xlsx.New()
sheet, err := wb.AddSheet("订单")
if err != nil {
    return err
}
sheet.SetHeader(true)      // 首行加粗
sheet.SetFreezeHeader(true) // 冻结首行
if err := sheet.AppendStrings("订单号", "金额", "状态", "创建时间"); err != nil {
    return err
}
for _, order := range orders {
    if err := sheet.Append(order.ID, order.Amount, order.Status, order.CreatedAt); err != nil {
        return err
    }
}
if err := sheet.SetColumnWidth(1, 18); err != nil { // 0 基列索引
    return err
}

data, err := wb.Bytes()
if err != nil {
    return err
}
return c.Download(httpx.DownloadOptions{
    Filename:    "订单报表.xlsx",
    ContentType: "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
}, bytes.NewReader(data))
```

也可以 `wb.WriteFile("report.xlsx")` 或 `wb.Write(io.Writer)`。

### 支持的值类型

| Go 类型 | Excel 类型 | 读取时返回 |
|---|---|---|
| `string` | 内联字符串（不会被当作公式） | 原样 |
| `bool` | 布尔 | `TRUE` / `FALSE` |
| 各种 `int` / `uint` | 数字 | 十进制字符串 |
| `float32` / `float64` | 数字 | 数字字符串 |
| `time.Time` | 日期时间（自定义格式） | `YYYY-MM-DD` 或 `YYYY-MM-DD HH:MM:SS` |
| `json.Number` | 数字 | 数字字符串 |
| `nil` | 空单元格 | `""` |

- 单单元格文本上限 32767 字符；工作表最多 1048576 行、16384 列。
- 字符串以 `inlineStr` 写出，因此以 `=`、`+`、`-`、`@` 开头的用户内容不会变成公式。
- 日期按调用方传入的年月日时分秒写出（忽略时区与秒以下精度），早于 1900 年返回错误。
- 一个 `Workbook`/`Sheet` 不是并发安全的，多个 goroutine 请各自构建后合并。

### 多工作表与样式

```go
summary, _ := wb.AddSheet("汇总")
summary.AppendStrings("指标", "数值")
summary.Append("订单数", len(orders))

// 工作表名 1-31 字符，不能包含 []:*?/\，且大小写不敏感唯一。
```

当前写出样式包括：普通、加粗表头、日期时间；列宽与冻结首行。复杂样式
（合并单元格、条件格式、图表）建议使用专门的报表组件。

## 导入

```go
reader, err := xlsx.OpenFile(uploadPath) // 或 xlsx.Open(data)
if err != nil {
    return err
}
sheetNames := reader.Sheets()
rows, err := reader.Rows(sheetNames[0])
if err != nil {
    return err
}
for i, row := range rows {
    if i == 0 {
        continue // 表头
    }
    if len(row) < 4 {
        return fmt.Errorf("第 %d 行缺少列", i+1)
    }
    order, err := parseOrderRow(row)
    if err != nil {
        return fmt.Errorf("第 %d 行: %w", i+1, err)
    }
    // ...
}
```

读取兼容：

- 内联字符串、共享字符串、富文本多 run；
- 数字、布尔、日期（按 `styles.xml` 的 `numFmt` 识别）、公式缓存值；
- 稀疏单元格按列引用补齐空白；
- 多工作表按工作簿顺序返回。

`Rows` 返回 `[][]string`，布尔为 `TRUE`/`FALSE`，日期按样式转为字符串；空行返回空切片。
日期转换对 1900 年 3 月之前的序列值做了兼容处理。

### 资源限制

默认限制（可通过 `OpenWithLimits` / `OpenFileWithLimits` 调整）：

| 字段 | 默认值 | 说明 |
|---|---|---|
| `MaxWorkbookBytes` | 256 MiB | 输入文件大小 |
| `MaxUncompressed` | 512 MiB | ZIP 解压总量，防压缩炸弹 |
| `MaxEntries` | 10000 | ZIP 条目数 |
| `MaxRows` | 1048576 | 单表行数 |
| `MaxColumns` | 16384 | 单表列数 |
| `MaxCells` | 5000000 | 单表单元格总数（含稀疏空白） |

超过限制返回错误而不是 OOM。大文件导入建议先按业务限制调低上限，或在
Worker 中异步处理并分批写库；避免把整份表格直接加载进内存后再做重计算。

## 错误与校验

- `AddSheet`：空名、超长、非法字符、重名返回错误。
- `Append`：不支持的类型、NaN/Inf、超长文本、非法 UTF-8/XML 控制字符返回错误。
- `Open`/`OpenFile`：非 ZIP、缺少 `xl/workbook.xml`、关系缺失、样式/共享字符串损坏返回错误。
- `Rows`：未知工作表、非法单元格引用、超限返回错误。

导入时仍应做业务校验：列数、必填、数字/日期格式、枚举值、重复主键与权限；
不要因为文件来自后台就跳过校验。
