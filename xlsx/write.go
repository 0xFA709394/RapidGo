package xlsx

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"sort"
	"strconv"
	"time"
)

const xmlHeader = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n"

func (w *Workbook) writeTo(out io.Writer) error {
	if len(w.sheets) == 0 {
		if _, err := w.AddSheet("Sheet1"); err != nil {
			return err
		}
	}
	zw := zip.NewWriter(out)
	if err := addFile(zw, "[Content_Types].xml", contentTypesXML(w.sheets)); err != nil {
		return err
	}
	if err := addFile(zw, "_rels/.rels", rootRelsXML()); err != nil {
		return err
	}
	if err := addFile(zw, "xl/workbook.xml", workbookXML(w.sheets)); err != nil {
		return err
	}
	if err := addFile(zw, "xl/_rels/workbook.xml.rels", workbookRelsXML(w.sheets)); err != nil {
		return err
	}
	if err := addFile(zw, "xl/styles.xml", stylesXML()); err != nil {
		return err
	}
	for i, sheet := range w.sheets {
		data, err := sheetXML(sheet)
		if err != nil {
			return err
		}
		if err := addFile(zw, fmt.Sprintf("xl/worksheets/sheet%d.xml", i+1), data); err != nil {
			return err
		}
	}
	return zw.Close()
}

func addFile(zw *zip.Writer, name string, data []byte) error {
	header := &zip.FileHeader{Name: name, Method: zip.Deflate}
	header.SetMode(0o644)
	writer, err := zw.CreateHeader(header)
	if err != nil {
		return fmt.Errorf("xlsx: create %s: %w", name, err)
	}
	if _, err := writer.Write(data); err != nil {
		return fmt.Errorf("xlsx: write %s: %w", name, err)
	}
	return nil
}

func contentTypesXML(sheets []*Sheet) []byte {
	var b bytes.Buffer
	b.WriteString(xmlHeader)
	b.WriteString(`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">`)
	b.WriteString(`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>`)
	b.WriteString(`<Default Extension="xml" ContentType="application/xml"/>`)
	b.WriteString(`<Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/>`)
	b.WriteString(`<Override PartName="/xl/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.styles+xml"/>`)
	for i := range sheets {
		fmt.Fprintf(&b, `<Override PartName="/xl/worksheets/sheet%d.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>`, i+1)
	}
	b.WriteString(`</Types>`)
	return b.Bytes()
}

func rootRelsXML() []byte {
	return []byte(xmlHeader + `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
		`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/>` +
		`</Relationships>`)
}

func workbookXML(sheets []*Sheet) []byte {
	var b bytes.Buffer
	b.WriteString(xmlHeader)
	b.WriteString(`<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">`)
	b.WriteString(`<bookViews><workbookView/></bookViews><sheets>`)
	for i, sheet := range sheets {
		fmt.Fprintf(&b, `<sheet name="%s" sheetId="%d" r:id="rId%d"/>`, escapeXML(sheet.name), i+1, i+1)
	}
	b.WriteString(`</sheets><calcPr calcId="191029"/></workbook>`)
	return b.Bytes()
}

func workbookRelsXML(sheets []*Sheet) []byte {
	var b bytes.Buffer
	b.WriteString(xmlHeader)
	b.WriteString(`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">`)
	for i := range sheets {
		fmt.Fprintf(&b, `<Relationship Id="rId%d" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet%d.xml"/>`, i+1, i+1)
	}
	fmt.Fprintf(&b, `<Relationship Id="rId%d" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/>`, len(sheets)+1)
	b.WriteString(`</Relationships>`)
	return b.Bytes()
}

// 样式：0 普通，1 加粗表头，2 日期时间（numFmt 164）。
func stylesXML() []byte {
	return []byte(xmlHeader + `<styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">` +
		`<numFmts count="1"><numFmt numFmtId="164" formatCode="yyyy-mm-dd hh:mm:ss"/></numFmts>` +
		`<fonts count="2"><font><sz val="11"/><color theme="1"/><name val="Calibri"/><family val="2"/></font>` +
		`<font><b/><sz val="11"/><color theme="1"/><name val="Calibri"/><family val="2"/></font></fonts>` +
		`<fills count="2"><fill><patternFill patternType="none"/></fill><fill><patternFill patternType="gray125"/></fill></fills>` +
		`<borders count="1"><border><left/><right/><top/><bottom/><diagonal/></border></borders>` +
		`<cellStyleXfs count="1"><xf numFmtId="0" fontId="0" fillId="0" borderId="0"/></cellStyleXfs>` +
		`<cellXfs count="3">` +
		`<xf numFmtId="0" fontId="0" fillId="0" borderId="0" xfId="0"/>` +
		`<xf numFmtId="0" fontId="1" fillId="0" borderId="0" xfId="0" applyFont="1"/>` +
		`<xf numFmtId="164" fontId="0" fillId="0" borderId="0" xfId="0" applyNumberFormat="1"/>` +
		`</cellXfs>` +
		`<cellStyles count="1"><cellStyle name="Normal" xfId="0" builtinId="0"/></cellStyles>` +
		`</styleSheet>`)
}

func sheetXML(sheet *Sheet) ([]byte, error) {
	var b bytes.Buffer
	b.WriteString(xmlHeader)
	b.WriteString(`<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">`)

	maxCols := 0
	for _, row := range sheet.rows {
		if len(row) > maxCols {
			maxCols = len(row)
		}
	}
	lastCell := "A1"
	if maxCols > 0 && len(sheet.rows) > 0 {
		lastCell = fmt.Sprintf("%s%d", columnName(maxCols-1), len(sheet.rows))
	}
	fmt.Fprintf(&b, `<dimension ref="A1:%s"/>`, lastCell)

	b.WriteString(`<sheetViews><sheetView workbookViewId="0">`)
	if sheet.freezeHeader {
		b.WriteString(`<pane ySplit="1" topLeftCell="A2" activePane="bottomLeft" state="frozen"/>`)
		b.WriteString(`<selection pane="bottomLeft" activeCell="A2" sqref="A2"/>`)
	}
	b.WriteString(`</sheetView></sheetViews><sheetFormatPr defaultRowHeight="15"/>`)

	if len(sheet.widths) > 0 {
		cols := make([]int, 0, len(sheet.widths))
		for col := range sheet.widths {
			cols = append(cols, col)
		}
		sort.Ints(cols)
		b.WriteString(`<cols>`)
		for _, col := range cols {
			fmt.Fprintf(&b, `<col min="%d" max="%d" width="%s" customWidth="1"/>`, col+1, col+1, formatFloat(sheet.widths[col]))
		}
		b.WriteString(`</cols>`)
	}

	b.WriteString(`<sheetData>`)
	for rowIndex, row := range sheet.rows {
		fmt.Fprintf(&b, `<row r="%d">`, rowIndex+1)
		for colIndex, value := range row {
			if value == nil {
				continue
			}
			ref := columnName(colIndex) + strconv.Itoa(rowIndex+1)
			style := 0
			if sheet.header && rowIndex == 0 {
				style = 1
			}
			if err := writeCell(&b, ref, value, style); err != nil {
				return nil, err
			}
		}
		b.WriteString(`</row>`)
	}
	b.WriteString(`</sheetData>`)
	b.WriteString(`<pageMargins left="0.7" right="0.7" top="0.75" bottom="0.75" header="0.3" footer="0.3"/>`)
	b.WriteString(`</worksheet>`)
	return b.Bytes(), nil
}

func writeCell(b *bytes.Buffer, ref string, value any, style int) error {
	styleAttr := ""
	if style != 0 {
		styleAttr = fmt.Sprintf(` s="%d"`, style)
	}
	switch v := value.(type) {
	case string:
		fmt.Fprintf(b, `<c r="%s" t="inlineStr"%s><is><t xml:space="preserve">%s</t></is></c>`, ref, styleAttr, escapeXML(v))
	case bool:
		n := "0"
		if v {
			n = "1"
		}
		fmt.Fprintf(b, `<c r="%s" t="b"%s><v>%s</v></c>`, ref, styleAttr, n)
	case int:
		fmt.Fprintf(b, `<c r="%s"%s><v>%d</v></c>`, ref, styleAttr, v)
	case int8:
		fmt.Fprintf(b, `<c r="%s"%s><v>%d</v></c>`, ref, styleAttr, v)
	case int16:
		fmt.Fprintf(b, `<c r="%s"%s><v>%d</v></c>`, ref, styleAttr, v)
	case int32:
		fmt.Fprintf(b, `<c r="%s"%s><v>%d</v></c>`, ref, styleAttr, v)
	case int64:
		fmt.Fprintf(b, `<c r="%s"%s><v>%d</v></c>`, ref, styleAttr, v)
	case uint:
		fmt.Fprintf(b, `<c r="%s"%s><v>%d</v></c>`, ref, styleAttr, v)
	case uint8:
		fmt.Fprintf(b, `<c r="%s"%s><v>%d</v></c>`, ref, styleAttr, v)
	case uint16:
		fmt.Fprintf(b, `<c r="%s"%s><v>%d</v></c>`, ref, styleAttr, v)
	case uint32:
		fmt.Fprintf(b, `<c r="%s"%s><v>%d</v></c>`, ref, styleAttr, v)
	case uint64:
		fmt.Fprintf(b, `<c r="%s"%s><v>%s</v></c>`, ref, styleAttr, strconv.FormatUint(v, 10))
	case float32:
		fmt.Fprintf(b, `<c r="%s"%s><v>%s</v></c>`, ref, styleAttr, formatFloat(float64(v)))
	case float64:
		fmt.Fprintf(b, `<c r="%s"%s><v>%s</v></c>`, ref, styleAttr, formatFloat(v))
	case time.Time:
		serial := timeToSerial(v)
		fmt.Fprintf(b, `<c r="%s" s="2"><v>%s</v></c>`, ref, formatFloat(serial))
	case json.Number:
		fmt.Fprintf(b, `<c r="%s"%s><v>%s</v></c>`, ref, styleAttr, v.String())
	default:
		return fmt.Errorf("xlsx: unsupported cell type %T", value)
	}
	return nil
}

func formatFloat(v float64) string {
	return strconv.FormatFloat(v, 'g', -1, 64)
}

func timeToSerial(t time.Time) float64 {
	local := time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), 0, time.UTC)
	epoch := time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC)
	return local.Sub(epoch).Hours() / 24
}

func escapeXML(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}
