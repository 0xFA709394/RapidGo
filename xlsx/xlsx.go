// Package xlsx 提供无第三方依赖的 XLSX 读写：Workbook/Sheet 构建、
// 内联字符串与日期样式写出，以及兼容 Office/OpenPyXL 的读取与类型转换。
package xlsx

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// MaxRows 是 Excel 工作表行数上限（含表头）。
	MaxRows = 1048576
	// MaxColumns 是 Excel 工作表列数上限。
	MaxColumns = 16384
	// MaxCellText 是单个单元格文本长度上限。
	MaxCellText = 32767
)

// Workbook 是一个 XLSX 工作簿。
type Workbook struct {
	sheets []*Sheet
}

// New 创建空工作簿；写出时若没有工作表会自动补一个 Sheet1。
func New() *Workbook { return &Workbook{} }

// Sheet 是一张工作表。
type Sheet struct {
	name         string
	rows         [][]any
	widths       map[int]float64
	header       bool
	freezeHeader bool
}

// Name 返回工作表名。
func (s *Sheet) Name() string { return s.name }

// RowCount 返回已写入行数。
func (s *Sheet) RowCount() int { return len(s.rows) }

// AddSheet 新增工作表。名称 1-31 字符，不能包含 []:*?/\，且大小写不敏感唯一。
func (w *Workbook) AddSheet(name string) (*Sheet, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, fmt.Errorf("xlsx: sheet name required")
	}
	if utf8.RuneCountInString(name) > 31 {
		return nil, fmt.Errorf("xlsx: sheet name %q exceeds 31 characters", name)
	}
	if strings.ContainsAny(name, `[]:*?/\`) {
		return nil, fmt.Errorf("xlsx: sheet name %q contains invalid characters", name)
	}
	for _, existing := range w.sheets {
		if strings.EqualFold(existing.name, name) {
			return nil, fmt.Errorf("xlsx: duplicate sheet name %q", name)
		}
	}
	sheet := &Sheet{name: name, widths: map[int]float64{}}
	w.sheets = append(w.sheets, sheet)
	return sheet, nil
}

// Sheets 返回工作表快照。
func (w *Workbook) Sheets() []*Sheet {
	out := make([]*Sheet, len(w.sheets))
	copy(out, w.sheets)
	return out
}

// Sheet 按名称（大小写不敏感）查找工作表。
func (w *Workbook) Sheet(name string) *Sheet {
	for _, s := range w.sheets {
		if strings.EqualFold(s.name, name) {
			return s
		}
	}
	return nil
}

// Append 追加一行。支持 nil、string、bool、整数、浮点、time.Time、json.Number。
func (s *Sheet) Append(values ...any) error {
	if len(s.rows) >= MaxRows {
		return fmt.Errorf("xlsx: sheet %q exceeds %d rows", s.name, MaxRows)
	}
	if len(values) > MaxColumns {
		return fmt.Errorf("xlsx: sheet %q exceeds %d columns", s.name, MaxColumns)
	}
	row := make([]any, len(values))
	for i, v := range values {
		switch value := v.(type) {
		case nil:
		case string:
			if !utf8.ValidString(value) {
				return fmt.Errorf("xlsx: cell %s%d contains invalid UTF-8", columnName(i), len(s.rows)+1)
			}
			if utf8.RuneCountInString(value) > MaxCellText {
				return fmt.Errorf("xlsx: cell %s%d text exceeds %d characters", columnName(i), len(s.rows)+1, MaxCellText)
			}
			if !validXMLText(value) {
				return fmt.Errorf("xlsx: cell %s%d contains control characters not allowed in XML", columnName(i), len(s.rows)+1)
			}
		case bool:
		case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		case float32:
			if math.IsNaN(float64(value)) || math.IsInf(float64(value), 0) {
				return fmt.Errorf("xlsx: cell %s%d contains NaN/Inf", columnName(i), len(s.rows)+1)
			}
		case float64:
			if math.IsNaN(value) || math.IsInf(value, 0) {
				return fmt.Errorf("xlsx: cell %s%d contains NaN/Inf", columnName(i), len(s.rows)+1)
			}
		case time.Time:
			if value.Year() < 1900 {
				return fmt.Errorf("xlsx: cell %s%d date before 1900 is not supported", columnName(i), len(s.rows)+1)
			}
		case json.Number:
			if _, err := value.Float64(); err != nil {
				return fmt.Errorf("xlsx: cell %s%d invalid number %q", columnName(i), len(s.rows)+1, value.String())
			}
		default:
			return fmt.Errorf("xlsx: cell %s%d unsupported type %T", columnName(i), len(s.rows)+1, v)
		}
		row[i] = v
	}
	s.rows = append(s.rows, row)
	return nil
}

// AppendStrings 追加一行字符串。
func (s *Sheet) AppendStrings(values ...string) error {
	row := make([]any, len(values))
	for i, v := range values {
		row[i] = v
	}
	return s.Append(row...)
}

// SetColumnWidth 设置列宽（col 从 0 开始，1-255）。
func (s *Sheet) SetColumnWidth(col int, width float64) error {
	if col < 0 || col >= MaxColumns {
		return fmt.Errorf("xlsx: column index %d out of range", col)
	}
	if width <= 0 || width > 255 {
		return fmt.Errorf("xlsx: column width %.2f out of range", width)
	}
	if s.widths == nil {
		s.widths = map[int]float64{}
	}
	s.widths[col] = width
	return nil
}

// SetHeader 把首行按表头样式（加粗）输出。
func (s *Sheet) SetHeader(header bool) { s.header = header }

// SetFreezeHeader 冻结首行，便于滚动查看大表。
func (s *Sheet) SetFreezeHeader(freeze bool) { s.freezeHeader = freeze }

// Write 将工作簿写入 w。
func (w *Workbook) Write(out io.Writer) error {
	return w.writeTo(out)
}

// Bytes 返回 XLSX 字节内容。
func (w *Workbook) Bytes() ([]byte, error) {
	var buf bytes.Buffer
	if err := w.writeTo(&buf); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// WriteFile 写入文件。
func (w *Workbook) WriteFile(path string) error {
	data, err := w.Bytes()
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

func validXMLText(s string) bool {
	for _, r := range s {
		if r == '\t' || r == '\n' || r == '\r' {
			continue
		}
		if r < 0x20 || (r >= 0x7F && r <= 0x9F) || r == 0xFFFE || r == 0xFFFF {
			return false
		}
	}
	return true
}

func columnName(index int) string {
	name := make([]byte, 0, 3)
	for index >= 0 {
		name = append([]byte{byte('A' + index%26)}, name...)
		index = index/26 - 1
	}
	return string(name)
}

func columnIndex(name string) int {
	index := 0
	for i := 0; i < len(name); i++ {
		c := name[i]
		if c >= 'a' && c <= 'z' {
			c -= 'a' - 'A'
		}
		if c < 'A' || c > 'Z' {
			return -1
		}
		index = index*26 + int(c-'A'+1)
	}
	return index - 1
}
