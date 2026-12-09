package httpx

import (
	"encoding/csv"
	"mime"
	"strings"

	"github.com/rapidgo/rapidgo/errorsx"
)

// CSVOptions 配置 CSV 下载。默认写 UTF-8 BOM，并转义电子表格公式前缀。
type CSVOptions struct {
	Filename      string
	SkipBOM       bool
	AllowFormulas bool
}

// CSVWriter 包装标准 csv.Writer，逐行写出并默认防止公式注入。
type CSVWriter struct {
	writer        *csv.Writer
	allowFormulas bool
}

// CSV 以流式响应导出 CSV。fn 应在验证数据后逐行写入；响应开始后不能再替换成 JSON 错误页。
func (c *Ctx) CSV(opts CSVOptions, fn func(writer *CSVWriter) error) error {
	if opts.Filename == "" || strings.ContainsAny(opts.Filename, "\r\n\x00/\\") {
		return errorsx.New(errorsx.CodeBadRequest, "invalid CSV filename")
	}
	if fn == nil {
		return errorsx.New(errorsx.CodeBadRequest, "CSV writer required")
	}
	disposition := mime.FormatMediaType("attachment", map[string]string{"filename": opts.Filename})
	if disposition == "" {
		return errorsx.New(errorsx.CodeBadRequest, "invalid CSV filename")
	}
	header := c.W.Header()
	header.Set("Content-Type", "text/csv; charset=utf-8")
	header.Set("Content-Disposition", disposition)
	header.Set("Cache-Control", "no-store")
	header.Set("X-Content-Type-Options", "nosniff")
	c.W.WriteHeader(200)
	c.wrote = true
	if !opts.SkipBOM {
		if _, err := c.W.Write([]byte{0xEF, 0xBB, 0xBF}); err != nil {
			return err
		}
	}
	writer := &CSVWriter{writer: csv.NewWriter(c.W), allowFormulas: opts.AllowFormulas}
	if err := fn(writer); err != nil {
		return err
	}
	writer.writer.Flush()
	if err := writer.writer.Error(); err != nil {
		return errorsx.Wrap(err, errorsx.CodeInternal, "write CSV failed")
	}
	return nil
}

// Write 写入一条记录，不修改调用方切片。
func (w *CSVWriter) Write(record []string) error {
	row := append([]string(nil), record...)
	if !w.allowFormulas {
		for i, cell := range row {
			row[i] = SafeCSVCell(cell)
		}
	}
	return w.writer.Write(row)
}

// WriteAll 逐行写入全部记录，便于小数据集使用。
func (w *CSVWriter) WriteAll(records [][]string) error {
	for _, record := range records {
		if err := w.Write(record); err != nil {
			return err
		}
	}
	return nil
}

// SafeCSVCell 对可能被 Excel 等解释为公式的单元格添加文本前缀。
func SafeCSVCell(cell string) string {
	trimmed := strings.TrimLeft(cell, " \t\r\n")
	if trimmed == "" {
		return cell
	}
	switch trimmed[0] {
	case '=', '+', '-', '@':
		return "'" + cell
	default:
		return cell
	}
}
