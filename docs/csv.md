# CSV 报表导出

`httpx.Ctx.CSV` 使用标准 `encoding/csv` 流式写出下载响应，适合订单、财务和运营报表，
不需要先把全部内容拼接成字符串或文件。

## 基本导出

```go
func (h *Handler) Export(c *httpx.Ctx) error {
    if err := validateExportQuery(c.R); err != nil {
        return err // 在响应开始前完成参数和权限校验。
    }
    return c.CSV(httpx.CSVOptions{Filename: "订单报表.csv"}, func(w *httpx.CSVWriter) error {
        if err := w.Write([]string{"订单号", "金额", "备注"}); err != nil {
            return err
        }
        rows, err := h.db.WithContext(c.R.Context()).Select("id", "amount", "remark").Rows()
        if err != nil {
            return err
        }
        defer rows.Close()
        for rows.Next() {
            var id, amount, remark string
            if err := rows.Scan(&id, &amount, &remark); err != nil {
                return err
            }
            if err := w.Write([]string{id, amount, remark}); err != nil {
                return err
            }
        }
        return rows.Err()
    })
}
```

响应自动设置 `text/csv`、附件 Content-Disposition、no-store 和 nosniff。默认写 UTF-8
BOM，方便 Excel 正确识别中文；`SkipBOM=true` 可关闭。小数据集也可使用 WriteAll。

## 公式注入防护

默认将以 `= + - @` 开头的单元格视为潜在电子表格公式，并添加 `'` 文本前缀，
包括前面带空白的形式。这是为了防止导出的用户输入在 Excel 打开时执行公式。
负数也会按文本保护；如业务必须保留可信公式，可设置 `AllowFormulas=true`，但只能用于
完全由服务端生成、不可被用户控制的内容。

标准 CSV 的逗号、双引号和换行转义由 encoding/csv 处理。SafeCSVCell 也可单独用于其他
导出实现。Write 不修改调用方原始记录切片。

## 错误与大数据边界

开始 CSV 响应后不能再替换为统一 JSON 错误页，因此查询条件、权限和文件名必须先校验。
回调或 Flush 错误会原样/包装返回供日志记录，客户端可能收到不完整文件，应结合业务
校验和重试处理。Filename 拒绝换行、NUL 和路径分隔符，防止 Header 注入。

数据库导出应使用流式 Rows 和合理批次，避免全量加载。超大报表、分钟级生成或需要
断点续传时，建议通过 Worker/MQ 异步生成到 `storage.Store`，完成后向用户提供带时效的
下载地址，而不是长期占用 HTTP 请求和数据库连接。
