package xlsx

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"math"
	"os"
	"path"
	"strconv"
	"strings"
	"time"
)

// Limits 限制读取工作簿的资源占用，防止超大文件或压缩炸弹。
type Limits struct {
	MaxWorkbookBytes int64
	MaxUncompressed  int64
	MaxEntries       int
	MaxRows          int
	MaxColumns       int
	MaxCells         int
}

// DefaultLimits 返回默认读取限制：256MB 输入、512MB 解压、1 万条目、
// 1048576 行、16384 列、500 万单元格。
func DefaultLimits() Limits {
	return Limits{
		MaxWorkbookBytes: 256 << 20,
		MaxUncompressed:  512 << 20,
		MaxEntries:       10000,
		MaxRows:          MaxRows,
		MaxColumns:       MaxColumns,
		MaxCells:         5_000_000,
	}
}

// Reader 是只读 XLSX 工作簿。
type Reader struct {
	zr            *zip.Reader
	files         map[string]*zip.File
	sheets        []sheetRef
	sharedStrings []string
	dateStyles    map[int]bool
	limits        Limits
}

type sheetRef struct {
	name string
	path string
}

// Open 使用默认限制打开 XLSX 字节内容。
func Open(data []byte) (*Reader, error) {
	return OpenWithLimits(data, DefaultLimits())
}

// OpenWithLimits 使用自定义限制打开 XLSX 字节内容。
func OpenWithLimits(data []byte, limits Limits) (*Reader, error) {
	limits = normalizeLimits(limits)
	if int64(len(data)) > limits.MaxWorkbookBytes {
		return nil, fmt.Errorf("xlsx: workbook exceeds %d bytes", limits.MaxWorkbookBytes)
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("xlsx: open zip: %w", err)
	}
	if len(zr.File) > limits.MaxEntries {
		return nil, fmt.Errorf("xlsx: too many zip entries (%d)", len(zr.File))
	}
	r := &Reader{zr: zr, files: map[string]*zip.File{}, limits: limits}
	var total uint64
	for _, f := range zr.File {
		r.files[f.Name] = f
		total += f.UncompressedSize64
	}
	if total > uint64(limits.MaxUncompressed) {
		return nil, fmt.Errorf("xlsx: uncompressed size %d exceeds %d", total, limits.MaxUncompressed)
	}
	if err := r.loadWorkbook(); err != nil {
		return nil, err
	}
	if err := r.loadSharedStrings(); err != nil {
		return nil, err
	}
	if err := r.loadStyles(); err != nil {
		return nil, err
	}
	return r, nil
}

// OpenFile 读取并打开 XLSX 文件。
func OpenFile(filesystemPath string) (*Reader, error) {
	return OpenFileWithLimits(filesystemPath, DefaultLimits())
}

// OpenFileWithLimits 使用自定义限制打开 XLSX 文件。
func OpenFileWithLimits(filesystemPath string, limits Limits) (*Reader, error) {
	limits = normalizeLimits(limits)
	info, err := os.Stat(filesystemPath)
	if err != nil {
		return nil, fmt.Errorf("xlsx: stat %s: %w", filesystemPath, err)
	}
	if info.Size() > limits.MaxWorkbookBytes {
		return nil, fmt.Errorf("xlsx: workbook exceeds %d bytes", limits.MaxWorkbookBytes)
	}
	data, err := os.ReadFile(filesystemPath)
	if err != nil {
		return nil, fmt.Errorf("xlsx: read %s: %w", filesystemPath, err)
	}
	return OpenWithLimits(data, limits)
}

// Sheets 返回工作表名称，顺序与工作簿一致。
func (r *Reader) Sheets() []string {
	out := make([]string, len(r.sheets))
	for i, s := range r.sheets {
		out[i] = s.name
	}
	return out
}

// Rows 读取指定工作表，返回按行/列展开的字符串矩阵。
// 布尔值返回 TRUE/FALSE，日期按样式转换为 YYYY-MM-DD 或 YYYY-MM-DD HH:MM:SS。
func (r *Reader) Rows(sheet string) ([][]string, error) {
	ref, ok := r.findSheet(sheet)
	if !ok {
		return nil, fmt.Errorf("xlsx: sheet %q not found", sheet)
	}
	file, ok := r.files[ref.path]
	if !ok {
		return nil, fmt.Errorf("xlsx: sheet part %s missing", ref.path)
	}
	data, err := r.readPart(file)
	if err != nil {
		return nil, err
	}
	var worksheet struct {
		SheetData struct {
			Rows []rowXML `xml:"row"`
		} `xml:"sheetData"`
	}
	if err := xml.Unmarshal(data, &worksheet); err != nil {
		return nil, fmt.Errorf("xlsx: parse sheet %q: %w", ref.name, err)
	}

	var out [][]string
	nextRow := 1
	cells := 0
	for _, row := range worksheet.SheetData.Rows {
		rowNum := row.R
		if rowNum <= 0 {
			rowNum = nextRow
		}
		nextRow = rowNum + 1
		if rowNum > r.limits.MaxRows {
			return nil, fmt.Errorf("xlsx: row %d exceeds limit %d", rowNum, r.limits.MaxRows)
		}
		for len(out) < rowNum-1 {
			out = append(out, []string{})
		}
		values := make([]string, 0, len(row.Cells))
		nextCol := 0
		for _, cell := range row.Cells {
			col := nextCol
			if cell.Ref != "" {
				col = columnIndexFromRef(cell.Ref)
				if col < 0 {
					return nil, fmt.Errorf("xlsx: invalid cell reference %q", cell.Ref)
				}
			}
			if col >= r.limits.MaxColumns {
				return nil, fmt.Errorf("xlsx: column %d exceeds limit %d", col+1, r.limits.MaxColumns)
			}
			for len(values) <= col {
				values = append(values, "")
			}
			value, err := r.cellValue(cell)
			if err != nil {
				return nil, err
			}
			values[col] = value
			nextCol = col + 1
		}
		cells += len(values)
		if cells > r.limits.MaxCells {
			return nil, fmt.Errorf("xlsx: cell count exceeds limit %d", r.limits.MaxCells)
		}
		out = append(out, values)
	}
	return out, nil
}

func (r *Reader) findSheet(name string) (sheetRef, bool) {
	for _, s := range r.sheets {
		if s.name == name {
			return s, true
		}
	}
	for _, s := range r.sheets {
		if strings.EqualFold(s.name, name) {
			return s, true
		}
	}
	return sheetRef{}, false
}

func (r *Reader) loadWorkbook() error {
	file, ok := r.files["xl/workbook.xml"]
	if !ok {
		return fmt.Errorf("xlsx: xl/workbook.xml missing")
	}
	data, err := r.readPart(file)
	if err != nil {
		return err
	}
	var workbook struct {
		Sheets []struct {
			Name string `xml:"name,attr"`
			RID  string `xml:"id,attr"`
		} `xml:"sheets>sheet"`
	}
	if err := xml.Unmarshal(data, &workbook); err != nil {
		return fmt.Errorf("xlsx: parse workbook: %w", err)
	}
	if len(workbook.Sheets) == 0 {
		return fmt.Errorf("xlsx: workbook has no sheets")
	}
	rels, err := r.loadRels("xl/_rels/workbook.xml.rels")
	if err != nil {
		return err
	}
	for _, sheet := range workbook.Sheets {
		target, ok := rels[sheet.RID]
		if !ok {
			return fmt.Errorf("xlsx: sheet %q relationship %q missing", sheet.Name, sheet.RID)
		}
		if sheet.Name == "" {
			return fmt.Errorf("xlsx: empty sheet name")
		}
		r.sheets = append(r.sheets, sheetRef{name: sheet.Name, path: resolvePart(target)})
	}
	return nil
}

func (r *Reader) loadRels(name string) (map[string]string, error) {
	file, ok := r.files[name]
	if !ok {
		return nil, fmt.Errorf("xlsx: %s missing", name)
	}
	data, err := r.readPart(file)
	if err != nil {
		return nil, err
	}
	var rels struct {
		Items []struct {
			ID     string `xml:"Id,attr"`
			Target string `xml:"Target,attr"`
		} `xml:"Relationship"`
	}
	if err := xml.Unmarshal(data, &rels); err != nil {
		return nil, fmt.Errorf("xlsx: parse %s: %w", name, err)
	}
	out := map[string]string{}
	for _, item := range rels.Items {
		if item.ID != "" && item.Target != "" {
			out[item.ID] = item.Target
		}
	}
	return out, nil
}

func (r *Reader) loadSharedStrings() error {
	file, ok := r.files["xl/sharedStrings.xml"]
	if !ok {
		return nil
	}
	data, err := r.readPart(file)
	if err != nil {
		return err
	}
	var payload struct {
		Items []xmlText `xml:"si"`
	}
	if err := xml.Unmarshal(data, &payload); err != nil {
		return fmt.Errorf("xlsx: parse shared strings: %w", err)
	}
	if len(payload.Items) > r.limits.MaxCells {
		return fmt.Errorf("xlsx: shared string count exceeds limit %d", r.limits.MaxCells)
	}
	r.sharedStrings = make([]string, len(payload.Items))
	for i, item := range payload.Items {
		r.sharedStrings[i] = item.Text
	}
	return nil
}

func (r *Reader) loadStyles() error {
	r.dateStyles = map[int]bool{}
	file, ok := r.files["xl/styles.xml"]
	if !ok {
		return nil
	}
	data, err := r.readPart(file)
	if err != nil {
		return err
	}
	var styles struct {
		NumFmts []struct {
			ID   int    `xml:"numFmtId,attr"`
			Code string `xml:"formatCode,attr"`
		} `xml:"numFmts>numFmt"`
		Xfs []struct {
			NumFmtID int `xml:"numFmtId,attr"`
		} `xml:"cellXfs>xf"`
	}
	if err := xml.Unmarshal(data, &styles); err != nil {
		return fmt.Errorf("xlsx: parse styles: %w", err)
	}
	custom := map[int]string{}
	for _, nf := range styles.NumFmts {
		custom[nf.ID] = nf.Code
	}
	for index, xf := range styles.Xfs {
		if isDateFormat(xf.NumFmtID, custom[xf.NumFmtID]) {
			r.dateStyles[index] = true
		}
	}
	return nil
}

func (r *Reader) cellValue(cell cellXML) (string, error) {
	switch cell.Type {
	case "s":
		index, err := strconv.Atoi(strings.TrimSpace(cell.Value))
		if err != nil || index < 0 || index >= len(r.sharedStrings) {
			return "", fmt.Errorf("xlsx: invalid shared string index %q", cell.Value)
		}
		return r.sharedStrings[index], nil
	case "inlineStr":
		return cell.Inline, nil
	case "b":
		switch strings.TrimSpace(cell.Value) {
		case "1":
			return "TRUE", nil
		case "0":
			return "FALSE", nil
		default:
			return cell.Value, nil
		}
	case "str", "e":
		return cell.Value, nil
	case "", "n":
		if r.dateStyles[cell.Style] {
			return excelDate(cell.Value), nil
		}
		return cell.Value, nil
	default:
		return cell.Value, nil
	}
}

// excelDate 把 Excel 序列日期转换为字符串；解析失败时原样返回。
func excelDate(raw string) string {
	serial, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || serial < 0 {
		return raw
	}
	epoch := time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC)
	if serial < 61 {
		epoch = time.Date(1899, 12, 31, 0, 0, 0, 0, time.UTC)
	}
	seconds := int64(math.Round(serial * 86400))
	if seconds < 0 {
		return raw
	}
	t := epoch.Add(time.Duration(seconds) * time.Second)
	if seconds%86400 == 0 {
		return t.Format("2006-01-02")
	}
	return t.Format("2006-01-02 15:04:05")
}

func isDateFormat(id int, code string) bool {
	if (id >= 14 && id <= 22) || (id >= 45 && id <= 47) {
		return true
	}
	if code == "" {
		return false
	}
	// 去掉引号文本和 [颜色]/[条件] 块，只检查真正的格式占位符。
	var b strings.Builder
	inQuote := false
	inBracket := false
	for _, r := range strings.ToLower(code) {
		switch {
		case r == '"':
			inQuote = !inQuote
		case r == '[' && !inQuote:
			inBracket = true
		case r == ']' && !inQuote:
			inBracket = false
		case !inQuote && !inBracket:
			b.WriteRune(r)
		}
	}
	cleaned := b.String()
	return strings.ContainsAny(cleaned, "ydhs") || strings.Contains(cleaned, "m")
}

func (r *Reader) readPart(file *zip.File) ([]byte, error) {
	reader, err := file.Open()
	if err != nil {
		return nil, fmt.Errorf("xlsx: open %s: %w", file.Name, err)
	}
	defer reader.Close()
	limit := int64(file.UncompressedSize64) + 1
	if limit <= 1 || limit > r.limits.MaxUncompressed {
		limit = r.limits.MaxUncompressed + 1
	}
	data, err := io.ReadAll(io.LimitReader(reader, limit))
	if err != nil {
		return nil, fmt.Errorf("xlsx: read %s: %w", file.Name, err)
	}
	if int64(len(data)) > r.limits.MaxUncompressed {
		return nil, fmt.Errorf("xlsx: %s exceeds size limit", file.Name)
	}
	return data, nil
}

func resolvePart(target string) string {
	target = strings.ReplaceAll(target, "\\", "/")
	if strings.HasPrefix(target, "/") {
		return strings.TrimPrefix(target, "/")
	}
	return path.Clean(path.Join("xl", target))
}

func columnIndexFromRef(ref string) int {
	i := 0
	for i < len(ref) {
		c := ref[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') {
			i++
			continue
		}
		break
	}
	if i == 0 {
		return -1
	}
	return columnIndex(ref[:i])
}

func normalizeLimits(limits Limits) Limits {
	defaults := DefaultLimits()
	if limits.MaxWorkbookBytes <= 0 {
		limits.MaxWorkbookBytes = defaults.MaxWorkbookBytes
	}
	if limits.MaxUncompressed <= 0 {
		limits.MaxUncompressed = defaults.MaxUncompressed
	}
	if limits.MaxEntries <= 0 {
		limits.MaxEntries = defaults.MaxEntries
	}
	if limits.MaxRows <= 0 || limits.MaxRows > MaxRows {
		limits.MaxRows = defaults.MaxRows
	}
	if limits.MaxColumns <= 0 || limits.MaxColumns > MaxColumns {
		limits.MaxColumns = defaults.MaxColumns
	}
	if limits.MaxCells <= 0 {
		limits.MaxCells = defaults.MaxCells
	}
	return limits
}

// ---- XML 解析辅助 ----

type rowXML struct {
	R     int       `xml:"r,attr"`
	Cells []cellXML `xml:"c"`
}

type cellXML struct {
	Ref    string
	Type   string
	Style  int
	Value  string
	Inline string
}

func (c *cellXML) UnmarshalXML(decoder *xml.Decoder, start xml.StartElement) error {
	for _, attr := range start.Attr {
		switch attr.Name.Local {
		case "r":
			c.Ref = attr.Value
		case "t":
			c.Type = attr.Value
		case "s":
			c.Style, _ = strconv.Atoi(attr.Value)
		}
	}
	for {
		token, err := decoder.Token()
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
		switch element := token.(type) {
		case xml.StartElement:
			switch element.Name.Local {
			case "v":
				if err := decoder.DecodeElement(&c.Value, &element); err != nil {
					return err
				}
			case "is":
				text, err := decodeXMLText(decoder, element)
				if err != nil {
					return err
				}
				c.Inline = text
			default:
				if err := decoder.Skip(); err != nil {
					return err
				}
			}
		case xml.EndElement:
			if element.Name.Local == "c" {
				return nil
			}
		}
	}
}

type xmlText struct {
	Text string
}

func (t *xmlText) UnmarshalXML(decoder *xml.Decoder, start xml.StartElement) error {
	text, err := decodeXMLText(decoder, start)
	if err != nil {
		return err
	}
	t.Text = text
	return nil
}

// decodeXMLText 拼接元素内所有 <t> 文本，兼容富文本多 run。
func decodeXMLText(decoder *xml.Decoder, start xml.StartElement) (string, error) {
	var b strings.Builder
	depth := 0
	for {
		token, err := decoder.Token()
		if err != nil {
			if err == io.EOF {
				return b.String(), nil
			}
			return "", err
		}
		switch element := token.(type) {
		case xml.StartElement:
			if element.Name.Local == "t" {
				var text string
				if err := decoder.DecodeElement(&text, &element); err != nil {
					return "", err
				}
				b.WriteString(text)
				continue
			}
			depth++
		case xml.EndElement:
			if depth == 0 && element.Name.Local == start.Name.Local {
				return b.String(), nil
			}
			if depth > 0 {
				depth--
			}
		}
	}
}
