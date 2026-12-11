# PDF 生成

`pdf` 是零服务依赖的 PDF 生成器，支持：

- A4/自定义页面尺寸、多页
- 文本、自动换行段落
- 线条、矩形、填充/描边、颜色
- JPEG/PNG 图片（PNG 透明度转 SMask）
- 嵌入 TrueType 字体（可显示中文等 Unicode 字形）
- 标题/作者/主题元数据、Flate 压缩、标准交叉引用表

> 当前不包含 HTML/CSS 渲染、PDF/A 与字体子集化；复杂排版/自动分页需业务层控制。

## 字体

```go
font, err := pdf.LoadFontFile("fonts/NotoSansSC-Regular.ttf")
// 或 pdf.LoadFont(ttfBytes)
if err != nil {
    return err
}
```

- 只支持 TrueType 轮廓字体（TTF）；CFF/OTTO 请先转换为 TTF；
- 字体解析由框架内置 `pdf/ttf.go` 完成（head/hhea/hmtx/maxp/cmap/name），
  不再依赖 `golang.org/x/image`；支持 cmap format 0/4/6/12；
- 字体必须包含要显示的字符（中文字体需含对应汉字）；
- 字体以完整文件嵌入，文件体积会包含字体大小；生产请确认字体许可证允许嵌入；
- `Font` 由文档共享，同一字体只嵌入一次；不要并发复用同一个 Document。

## 生成

```go
doc := pdf.New() // A4；或 pdf.NewWithSize(width, height)
doc.SetTitle("订单 invoice")
doc.SetAuthor("RapidGo")

page := doc.AddPage()
page.SetFillColor(0.1, 0.1, 0.1)
if err := page.Text(font, 14, 50, 60, "Invoice #1001"); err != nil { ... }

bottom, err := page.Paragraph(font, 10, 50, 100, 495, 16,
    "感谢您的订单。以下为订单明细与付款说明……")
if err != nil { ... }

page.SetStrokeColor(0.8, 0.8, 0.8)
page.Line(50, bottom+10, 545, bottom+10)
page.Rect(50, bottom+20, 100, 24, true)

if err := doc.Write(w); err != nil { ... }
// 或 data, err := doc.Bytes()
```

坐标原点在**页面左上角**，y 向下；`Text` 的 y 是基线，`Paragraph` 的 top 是文本块顶部。

- `Paragraph` 按宽度自动换行（空格处优先，超长词/中文可按字断行），返回文本块底部 y；
- `Text` 只支持单行，包含换行会返回错误；
- `Rect(x,y,w,h,fill)`、`Line(x1,y1,x2,y2)` 可直接画表格边框与分隔线；
- `SetFillColor/SetStrokeColor` 使用 0-1 的 RGB；
- 多页：重复 `AddPage()`。

## 图片

```go
logo, err := pdf.LoadImageFile("logo.png")
if err != nil { ... }
page.Image(logo, 50, 40, 120, 48) // x, y, 宽, 高（拉伸到目标矩形）
```

- 支持 JPEG（直接 DCTDecode 嵌入，保持原压缩）与 PNG（解码为 RGB + Flate）；
- PNG alpha 写入 PDF `/SMask`，透明背景正常显示；
- 灰度 JPEG 使用 DeviceGray，CMYK JPEG 使用 DeviceCMYK + Decode；
- 默认 5000 万像素上限，防止解压炸弹；图片较大时先在 `imagex` 中缩放/压缩；
- `Page.Image` 会拉伸到指定宽高；需要等比缩放时自行计算宽高；
- 图片资源按文档去重，同一 Image 多次绘制只嵌入一次。

## 表格

```go
bottom, err := page.Table(font, 50, 120, []float64{240, 100, 120}, [][]string{
    {"项目", "数量", "金额"},
    {"服务器", "1", "100.00"},
    {"技术支持（含更长描述，会自动换行）", "12", "50.00"},
}, pdf.TableOptions{
    FontSize:   10,
    HeaderRows: 1,
    Padding:    6,
    HeaderFill: [3]float64{0.94, 0.94, 0.94},
})
```

- `widths` 为各列绝对宽度（点）；`HeaderRows` 指定表头行数；
- 单元格自动换行，行高取该行最高单元格；
- 表头背景、网格线、边框颜色/线宽可配置；
- 返回表格底部 y，便于继续绘制签名、合计等；
- 当前表格**不自动分页**：超过页面高度时需业务拆分为多页（按行调用 Table）。

## 自动分页 / 报表

`pdf.Flow` 按页面剩余空间自动分页排版段落与表格，适合长报表/合同：

```go
flow, err := pdf.NewFlow(doc, pdf.FlowOptions{
    Font: font, FontSize: 10, LineHeight: 15,
    Left: 50, Right: 50, Top: 50, Bottom: 50, Width: 495,
    Header: func(page *pdf.Page) error {
        return page.Text(font, 8, 50, 25, "ACME 月度账单")
    },
    Footer: func(page *pdf.Page, number int) error {
        return page.Text(font, 8, 50, page.Height()-20, fmt.Sprintf("第 %d 页", number))
    },
})
if err != nil { ... }

if err := flow.Paragraph("这是会自动跨页的长段落……"); err != nil { ... }
if err := flow.Table([]float64{250, 120, 125}, rows, pdf.TableOptions{HeaderRows: 1}); err != nil { ... }
```

- `Paragraph` 按内容宽度换行，空间不足自动新建页；
- `Table` 按行拆分，`HeaderRows` 表头在每页重复；
- `Header/Footer` 回调在新页/旧页时调用，可用于页码、公司抬头；
- `NewPage` 可手动分页；
- 单行/单行表格行高于整页内容区时返回错误，避免无限循环；
- 表格不会拆分单个超高行；需要时先缩短文本或减小字号。

## 表头/页脚

```go
for i, page := range pages {
    // 每页添加页脚
    page.Text(font, 8, 50, pageHeight-30, fmt.Sprintf("第 %d 页", i+1))
}
```

`page.Width()` / `page.Height()` 可取得当前页面尺寸。

## 边界与安全

- 文本内容按字形 ID 编码并放入十六进制字符串，不会被解释为 PDF 指令；
- 字体/图片来自可信来源；解析异常会返回错误，不会执行代码；
- 图片解码有像素上限，但大图仍会占用内存/CPU，建议上传时先压缩；
- 元数据字符串做了 PDF 转义；
- 敏感内容生成 PDF 后按对象存储权限保护，下载 URL 使用限时签名；
- 大文档建议异步生成（Worker/Outbox），避免阻塞 HTTP 请求；
- 不支持字体子集化，大字体/多字体文档体积较大；需要压缩字体可先用外部工具子集化。
