package xlsx

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"math"
	"os"
	"strings"
	"testing"
	"time"
)

func TestWriteAndRead(t *testing.T) {
	wb := New()
	sheet, err := wb.AddSheet("用户")
	if err != nil {
		t.Fatal(err)
	}
	sheet.SetHeader(true)
	sheet.SetFreezeHeader(true)
	if err := sheet.AppendStrings("ID", "姓名", "金额", "启用", "创建时间", "备注"); err != nil {
		t.Fatal(err)
	}
	created := time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := sheet.Append(1, "张三 & <李四>", 12.5, true, created, nil); err != nil {
		t.Fatal(err)
	}
	if err := sheet.Append(uint64(2), "line1\nline2", float32(0.25), false, time.Date(2024, 2, 3, 0, 0, 0, 0, time.UTC), "tail "); err != nil {
		t.Fatal(err)
	}
	if err := sheet.SetColumnWidth(1, 20); err != nil {
		t.Fatal(err)
	}
	data, err := wb.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	if len(data) == 0 {
		t.Fatal("empty workbook bytes")
	}
	reader, err := Open(data)
	if err != nil {
		t.Fatal(err)
	}
	if got := reader.Sheets(); len(got) != 1 || got[0] != "用户" {
		t.Fatalf("sheets = %v", got)
	}
	rows, err := reader.Rows("用户")
	if err != nil {
		t.Fatal(err)
	}
	want := [][]string{
		{"ID", "姓名", "金额", "启用", "创建时间", "备注"},
		{"1", "张三 & <李四>", "12.5", "TRUE", "2024-01-02 03:04:05"},
		{"2", "line1\nline2", "0.25", "FALSE", "2024-02-03", "tail "},
	}
	if !equalRows(rows, want) {
		t.Fatalf("rows = %#v\nwant %#v", rows, want)
	}
	// 名称大小写不敏感查找。
	if _, err := reader.Rows("用户"); err != nil {
		t.Fatal(err)
	}
	if _, err := reader.Rows("missing"); err == nil {
		t.Fatal("missing sheet should fail")
	}
}

func TestSheetsAndDefaults(t *testing.T) {
	wb := New()
	if _, err := wb.AddSheet(""); err == nil {
		t.Fatal("empty name should fail")
	}
	if _, err := wb.AddSheet(strings.Repeat("x", 32)); err == nil {
		t.Fatal("long name should fail")
	}
	if _, err := wb.AddSheet("a/b"); err == nil {
		t.Fatal("invalid character should fail")
	}
	if _, err := wb.AddSheet("Sheet1"); err != nil {
		t.Fatal(err)
	}
	if _, err := wb.AddSheet("sheet1"); err == nil {
		t.Fatal("duplicate name should fail")
	}
	if wb.Sheet("SHEET1") == nil {
		t.Fatal("Sheet lookup should be case-insensitive")
	}
	// 空工作簿自动补 Sheet1。
	data, err := New().Bytes()
	if err != nil {
		t.Fatal(err)
	}
	reader, err := Open(data)
	if err != nil {
		t.Fatal(err)
	}
	if got := reader.Sheets(); len(got) != 1 || got[0] != "Sheet1" {
		t.Fatalf("default sheets = %v", got)
	}
}

func TestAppendValidation(t *testing.T) {
	sheet, _ := New().AddSheet("S")
	if err := sheet.Append(struct{}{}); err == nil {
		t.Fatal("unsupported type should fail")
	}
	if err := sheet.Append(make(chan int)); err == nil {
		t.Fatal("channel should fail")
	}
	if err := sheet.Append(strings.Repeat("x", MaxCellText+1)); err == nil {
		t.Fatal("long text should fail")
	}
	if err := sheet.Append(math.Inf(1)); err == nil {
		t.Fatal("infinite float should fail")
	}
	values := make([]any, MaxColumns+1)
	if err := sheet.Append(values...); err == nil {
		t.Fatal("too many columns should fail")
	}
	if err := sheet.SetColumnWidth(-1, 10); err == nil {
		t.Fatal("negative column should fail")
	}
	if err := sheet.SetColumnWidth(0, 0); err == nil {
		t.Fatal("zero width should fail")
	}
	if err := sheet.Append(json.Number("12.5")); err != nil {
		t.Fatal(err)
	}
	if err := sheet.Append(json.Number("not-a-number")); err == nil {
		t.Fatal("invalid json number should fail")
	}
}

func TestReadOpenPyXLFixture(t *testing.T) {
	data, err := os.ReadFile("testdata/openpyxl.xlsx")
	if err != nil {
		t.Fatal(err)
	}
	reader, err := Open(data)
	if err != nil {
		t.Fatal(err)
	}
	if got := reader.Sheets(); !equalStrings(got, []string{"Orders", "Empty"}) {
		t.Fatalf("sheets = %v", got)
	}
	rows, err := reader.Rows("Orders")
	if err != nil {
		t.Fatal(err)
	}
	want := [][]string{
		{"ID", "Name", "Amount", "Active", "Created"},
		{"1", "张三", "12.5", "TRUE", "2024-01-02 03:04:05"},
		{"2", "Alice & <Bob>", "0.25", "FALSE", "2024-02-03"},
		{},
		{"", "", "", "", "", "", "sparse"},
		{},
		{""},
	}
	if !equalRows(rows, want) {
		t.Fatalf("rows = %#v\nwant %#v", rows, want)
	}
	empty, err := reader.Rows("Empty")
	if err != nil {
		t.Fatal(err)
	}
	if !equalRows(empty, [][]string{{}, {"", "中文"}}) {
		t.Fatalf("empty sheet = %#v", empty)
	}
}

func TestReadSharedStringsAndRichText(t *testing.T) {
	data := buildWorkbook(t, map[string]string{
		"xl/sharedStrings.xml": `<?xml version="1.0"?><sst xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><si><t>Hello</t></si><si><r><t>Rich</t></r><r><t> Text</t></r></si></sst>`,
		"xl/styles.xml":        `<?xml version="1.0"?><styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><numFmts count="1"><numFmt numFmtId="164" formatCode="yyyy-mm-dd"/></numFmts><cellXfs count="2"><xf numFmtId="0"/><xf numFmtId="164"/></cellXfs></styleSheet>`,
		"xl/worksheets/sheet1.xml": `<?xml version="1.0"?><worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData><row r="1">` +
			`<c r="A1" t="s"><v>0</v></c>` +
			`<c r="B1" t="s"><v>1</v></c>` +
			`<c r="C1" t="inlineStr"><is><r><t>In</t></r><r><t>line</t></r></is></c>` +
			`<c r="D1" t="b"><v>1</v></c>` +
			`<c r="E1" s="1" t="n"><v>45292</v></c>` +
			`<c r="F1" t="str"><v>formula</v></c>` +
			`<c r="G1" t="e"><v>#N/A</v></c>` +
			`<c r="H1" t="n"><v>42</v></c>` +
			`</row></sheetData></worksheet>`,
	})
	reader, err := Open(data)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := reader.Rows("Sheet1")
	if err != nil {
		t.Fatal(err)
	}
	want := [][]string{{"Hello", "Rich Text", "Inline", "TRUE", "2024-01-01", "formula", "#N/A", "42"}}
	if !equalRows(rows, want) {
		t.Fatalf("rows = %#v, want %#v", rows, want)
	}
}

func TestReadLimits(t *testing.T) {
	data, err := New().Bytes()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := OpenWithLimits(data, Limits{MaxWorkbookBytes: 10}); err == nil {
		t.Fatal("small byte limit should fail")
	}
	if _, err := OpenWithLimits(data, Limits{MaxEntries: 1}); err == nil {
		t.Fatal("entry limit should fail")
	}
	if _, err := OpenWithLimits(data, Limits{MaxUncompressed: 10}); err == nil {
		t.Fatal("uncompressed limit should fail")
	}
	if _, err := Open([]byte("not a zip")); err == nil {
		t.Fatal("invalid zip should fail")
	}
}

func TestReadRowLimit(t *testing.T) {
	data := buildWorkbook(t, map[string]string{
		"xl/worksheets/sheet1.xml": `<?xml version="1.0"?><worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData><row r="11"><c r="A11"><v>1</v></c></row></sheetData></worksheet>`,
	})
	reader, err := OpenWithLimits(data, Limits{MaxRows: 10, MaxColumns: 10})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reader.Rows("Sheet1"); err == nil {
		t.Fatal("row limit should fail")
	}
}

func TestDateConversion(t *testing.T) {
	cases := map[string]string{
		"45292":             "2024-01-01",
		"45293.12783564815": "2024-01-02 03:04:05",
		"45325":             "2024-02-03",
		"61":                "1900-03-01",
	}
	for raw, want := range cases {
		if got := excelDate(raw); got != want {
			t.Fatalf("excelDate(%s) = %q, want %q", raw, got, want)
		}
	}
	if got := excelDate("bad"); got != "bad" {
		t.Fatalf("invalid date = %q", got)
	}
}

func TestUnsupportedReaderCombinations(t *testing.T) {
	if _, err := OpenFile("/does/not/exist.xlsx"); err == nil {
		t.Fatal("missing file should fail")
	}
	// 缺少 workbook.xml
	if _, err := Open(buildZip(t, map[string]string{"[Content_Types].xml": "<Types/>"})); err == nil {
		t.Fatal("missing workbook should fail")
	}
	// 未知 sheet
	reader, err := Open(buildWorkbook(t, map[string]string{
		"xl/worksheets/sheet1.xml": `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData/></worksheet>`,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reader.Rows("nope"); err == nil {
		t.Fatal("unknown sheet should fail")
	}
}

func buildZip(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(content))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func buildWorkbook(t *testing.T, extra map[string]string) []byte {
	t.Helper()
	files := map[string]string{
		"[Content_Types].xml":        `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"/>`,
		"_rels/.rels":                `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"/>`,
		"xl/workbook.xml":            `<?xml version="1.0"?><workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets><sheet name="Sheet1" sheetId="1" r:id="rId1"/></sheets></workbook>`,
		"xl/_rels/workbook.xml.rels": `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/></Relationships>`,
	}
	for k, v := range extra {
		files[k] = v
	}
	return buildZip(t, files)
}

func equalRows(a, b [][]string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !equalStrings(a[i], b[i]) {
			return false
		}
	}
	return true
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
