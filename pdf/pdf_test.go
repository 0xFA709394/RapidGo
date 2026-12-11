package pdf

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"strconv"
	"strings"
	"testing"
)

func testFont(t *testing.T) *Font {
	t.Helper()
	data, err := os.ReadFile("testdata/goregular.ttf")
	if err != nil {
		t.Fatal(err)
	}
	font, err := LoadFont(data)
	if err != nil {
		t.Fatal(err)
	}
	return font
}

func TestDocumentTextAndStructure(t *testing.T) {
	font := testFont(t)
	doc := New()
	doc.SetTitle("Invoice")
	doc.SetAuthor("RapidGo")
	page := doc.AddPage()
	page.SetFillColor(0.1, 0.2, 0.3)
	if err := page.Text(font, 12, 50, 60, "Hello PDF"); err != nil {
		t.Fatal(err)
	}
	bottom, err := page.Paragraph(font, 10, 50, 100, 200, 14, "The quick brown fox jumps over the lazy dog. 中文需要字体支持。")
	if err != nil || bottom <= 100 {
		t.Fatalf("paragraph bottom=%v err=%v", bottom, err)
	}
	page.Line(50, bottom+10, 300, bottom+10)
	page.Rect(50, bottom+20, 100, 30, true)
	doc.AddPage()

	data, err := doc.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(data, []byte("%PDF-1.7")) || !bytes.HasSuffix(data, []byte("%%EOF\n")) {
		t.Fatalf("bad pdf boundaries")
	}
	text := string(data)
	for _, want := range []string{"/Type /Catalog", "/Type /Pages", "/Count 2", "/Subtype /Type0", "/Identity-H", "/FontFile2", "/ToUnicode", "/FlateDecode"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q", want)
		}
	}
	// startxref 指向 xref。
	idx := bytes.LastIndex(data, []byte("startxref\n"))
	if idx < 0 {
		t.Fatal("missing startxref")
	}
	rest := data[idx+len("startxref\n"):]
	end := bytes.IndexByte(rest, '\n')
	offset, err := strconv.Atoi(string(rest[:end]))
	if err != nil || offset < 0 || offset >= len(data) || !bytes.HasPrefix(data[offset:], []byte("xref")) {
		t.Fatalf("xref offset=%d err=%v", offset, err)
	}
	if doc.PageCount() != 2 {
		t.Fatalf("pages = %d", doc.PageCount())
	}
	// 内容流中应包含多行 Tj（段落换行）与绘图命令。
	content := page.content.String()
	if strings.Count(content, "Tj") < 2 || !strings.Contains(content, " re f") || !strings.Contains(content, " l S") {
		t.Fatalf("content = %q", content)
	}
}

func TestFontEmbeddingAndUnicode(t *testing.T) {
	font := testFont(t)
	doc := New()
	page := doc.AddPage()
	if err := page.Text(font, 12, 10, 20, "ABC 123"); err != nil {
		t.Fatal(err)
	}
	if len(font.used) == 0 {
		t.Fatal("no glyphs recorded")
	}
	data, err := doc.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	// ToUnicode CMap 应包含 A 的 UTF-16 码点。
	if !bytes.Contains(data, []byte("<0041>")) && !bytes.Contains(data, []byte("<41>")) {
		// compressed stream，不能直接断言；至少确认字体对象存在。
		if !bytes.Contains(data, []byte("/ToUnicode")) {
			t.Fatal("missing ToUnicode")
		}
	}
}

func TestWrapText(t *testing.T) {
	font := testFont(t)
	lines := wrapText(font, 12, "one two three four", 80)
	if len(lines) < 2 {
		t.Fatalf("lines = %#v", lines)
	}
	for _, line := range lines {
		if font.measure(line, 12) > 80.5 {
			t.Fatalf("line too wide: %q", line)
		}
	}
	if got := wrapText(font, 12, "", 80); len(got) != 0 {
		t.Fatalf("empty = %#v", got)
	}
}

func TestDocumentErrors(t *testing.T) {
	if _, err := New().Bytes(); err != ErrNoPages {
		t.Fatalf("empty = %v", err)
	}
	if _, err := LoadFont(nil); err == nil {
		t.Fatal("nil font should fail")
	}
	if _, err := LoadFont([]byte("not a font")); err == nil {
		t.Fatal("bad font should fail")
	}
	font := testFont(t)
	doc := New()
	page := doc.AddPage()
	if err := page.Text(font, 12, 0, 0, "a\nb"); err == nil {
		t.Fatal("newline should fail")
	}
	if err := page.Text(nil, 12, 0, 0, "x"); err == nil {
		t.Fatal("nil font should fail")
	}
	if err := page.Text(font, 0, 0, 0, "x"); err == nil {
		t.Fatal("zero size should fail")
	}
	if _, err := page.Paragraph(font, 12, 0, 0, 0, 1, "x"); err == nil {
		t.Fatal("zero width should fail")
	}
}

func TestWrite(t *testing.T) {
	font := testFont(t)
	doc := New()
	page := doc.AddPage()
	if err := page.Text(font, 10, 10, 10, "x"); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := doc.Write(&out); err != nil {
		t.Fatal(err)
	}
	if out.Len() == 0 {
		t.Fatal("empty output")
	}
}

func TestPDFImages(t *testing.T) {
	// PNG with alpha.
	rgba := image.NewNRGBA(image.Rect(0, 0, 2, 2))
	rgba.SetNRGBA(0, 0, color.NRGBA{R: 255, A: 255})
	rgba.SetNRGBA(1, 0, color.NRGBA{G: 255, A: 128})
	rgba.SetNRGBA(0, 1, color.NRGBA{B: 255, A: 255})
	rgba.SetNRGBA(1, 1, color.NRGBA{R: 10, G: 20, B: 30, A: 0})
	var pngData bytes.Buffer
	if err := png.Encode(&pngData, rgba); err != nil {
		t.Fatal(err)
	}
	pngImage, err := LoadImage(pngData.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if pngImage.Width() != 2 || pngImage.Height() != 2 || len(pngImage.rgb) != 12 || pngImage.alpha == nil {
		t.Fatalf("png image = %+v", pngImage)
	}
	doc := New()
	page := doc.AddPage()
	if err := page.Image(pngImage, 10, 20, 100, 100); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(page.content.String(), "/Im1 Do") {
		t.Fatalf("content = %q", page.content.String())
	}
	data, err := doc.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	if !strings.Contains(text, "/XObject") || !strings.Contains(text, "/SMask") ||
		!strings.Contains(text, "/Subtype /Image") || !strings.Contains(text, "/FlateDecode") {
		t.Fatalf("png pdf missing image objects")
	}

	// JPEG without alpha.
	jpegSrc := image.NewRGBA(image.Rect(0, 0, 2, 2))
	jpegSrc.Set(0, 0, color.RGBA{R: 255, A: 255})
	var jpegData bytes.Buffer
	if err := jpeg.Encode(&jpegData, jpegSrc, nil); err != nil {
		t.Fatal(err)
	}
	jpegImage, err := LoadImage(jpegData.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	doc = New()
	page = doc.AddPage()
	if err := page.Image(jpegImage, 0, 0, 50, 50); err != nil {
		t.Fatal(err)
	}
	data, _ = doc.Bytes()
	if !bytes.Contains(data, []byte("/DCTDecode")) {
		t.Fatal("jpeg DCTDecode missing")
	}
	if bytes.Contains(data, []byte("/SMask")) {
		t.Fatal("jpeg should not have SMask")
	}
}

func TestImageValidation(t *testing.T) {
	if _, err := LoadImage(nil); err == nil {
		t.Fatal("nil image should fail")
	}
	if _, err := LoadImage([]byte("not an image")); err == nil {
		t.Fatal("invalid image should fail")
	}
	doc := New()
	page := doc.AddPage()
	if err := page.Image(nil, 0, 0, 1, 1); err == nil {
		t.Fatal("nil image should fail")
	}
	img, err := LoadImage(func() []byte {
		var buf bytes.Buffer
		_ = png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 1, 1)))
		return buf.Bytes()
	}())
	if err != nil {
		t.Fatal(err)
	}
	if err := page.Image(img, 0, 0, 0, 1); err == nil {
		t.Fatal("zero width should fail")
	}
}

func TestTable(t *testing.T) {
	font := testFont(t)
	doc := New()
	page := doc.AddPage()
	rows := [][]string{
		{"Item", "Amount"},
		{"Hosting", "100.00"},
		{"Support with a much longer description that wraps", "50.00"},
	}
	bottom, err := page.Table(font, 40, 80, []float64{200, 100}, rows, TableOptions{HeaderRows: 1})
	if err != nil {
		t.Fatal(err)
	}
	if bottom <= 80 {
		t.Fatalf("bottom = %v", bottom)
	}
	content := page.content.String()
	if !strings.Contains(content, " re f") || strings.Count(content, "Tj") < len(rows)*2 {
		t.Fatalf("content missing table cells/header: %q", content)
	}
	if page.Width() <= 0 || page.Height() <= 0 {
		t.Fatal("page dimensions missing")
	}
}

func TestTableValidation(t *testing.T) {
	font := testFont(t)
	page := New().AddPage()
	for _, tc := range []struct {
		widths []float64
		rows   [][]string
		opts   TableOptions
	}{
		{nil, [][]string{{"a"}}, TableOptions{}},
		{[]float64{0}, [][]string{{"a"}}, TableOptions{}},
		{[]float64{10}, nil, TableOptions{}},
		{[]float64{10}, [][]string{{"a"}}, TableOptions{HeaderRows: -1}},
		{[]float64{10}, [][]string{{"a"}}, TableOptions{Padding: -1}},
	} {
		if _, err := page.Table(font, 0, 0, tc.widths, tc.rows, tc.opts); err == nil {
			t.Fatalf("case %+v should fail", tc)
		}
	}
	if _, err := page.Table(nil, 0, 0, []float64{10}, [][]string{{"a"}}, TableOptions{}); err == nil {
		t.Fatal("nil font should fail")
	}
}

func TestFlowAutoPagination(t *testing.T) {
	font := testFont(t)
	doc := NewWithSize(300, 300)
	headers, footers := 0, 0
	flow, err := NewFlow(doc, FlowOptions{
		Font: font, FontSize: 10, LineHeight: 14, Left: 30, Right: 30, Top: 30, Bottom: 30, Width: 240,
		Header: func(*Page) error { headers++; return nil },
		Footer: func(*Page, int) error { footers++; return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 20; i++ {
		if err := flow.Paragraph("This is a long paragraph used to force multiple page breaks in the flow layout. "); err != nil {
			t.Fatal(err)
		}
	}
	if doc.PageCount() < 2 || headers < 2 || footers < 1 {
		t.Fatalf("pages=%d headers=%d footers=%d", doc.PageCount(), headers, footers)
	}
	if flow.Y() < 30 || flow.Page() == nil {
		t.Fatalf("flow y=%v page=%v", flow.Y(), flow.Page())
	}
}

func TestFlowTablePagination(t *testing.T) {
	font := testFont(t)
	doc := NewWithSize(300, 300)
	flow, err := NewFlow(doc, FlowOptions{
		Font: font, FontSize: 9, LineHeight: 12, Left: 30, Right: 30, Top: 30, Bottom: 30, Width: 240,
	})
	if err != nil {
		t.Fatal(err)
	}
	rows := [][]string{{"Name", "Value"}}
	for i := 0; i < 30; i++ {
		rows = append(rows, []string{fmt.Sprintf("row-%d", i), "some value"})
	}
	if err := flow.Table([]float64{120, 120}, rows, TableOptions{HeaderRows: 1}); err != nil {
		t.Fatal(err)
	}
	if doc.PageCount() < 2 {
		t.Fatalf("pages = %d", doc.PageCount())
	}
	if err := flow.Table([]float64{120, 120}, nil, TableOptions{}); err != nil {
		t.Fatalf("empty table = %v", err)
	}
}

func TestFlowValidation(t *testing.T) {
	font := testFont(t)
	if _, err := NewFlow(nil, FlowOptions{Font: font}); err == nil {
		t.Fatal("nil doc should fail")
	}
	if _, err := NewFlow(New(), FlowOptions{}); err == nil {
		t.Fatal("nil font should fail")
	}
	if _, err := NewFlow(NewWithSize(100, 100), FlowOptions{Font: font, Left: -1}); err == nil {
		t.Fatal("negative margin should fail")
	}
	if _, err := NewFlow(NewWithSize(100, 100), FlowOptions{Font: font, Left: 80, Right: 80}); err == nil {
		t.Fatal("non-positive width should fail")
	}
	flow, _ := NewFlow(NewWithSize(200, 200), FlowOptions{Font: font, FontSize: 10, LineHeight: 14, Top: 20, Bottom: 20, Width: 100})
	if err := flow.Table([]float64{}, [][]string{{"a"}}, TableOptions{}); err == nil {
		t.Fatal("empty widths should fail")
	}
	if err := flow.Table([]float64{100}, [][]string{{strings.Repeat("x", 2000)}}, TableOptions{HeaderRows: 1}); err == nil {
		// 单行高于页面时返回错误。
		t.Fatal("oversized row should fail")
	}
	if _, err := TableHeight(font, []float64{100}, [][]string{{"a"}}, TableOptions{}); err != nil {
		t.Fatal(err)
	}
	if height, err := TableHeight(font, []float64{100}, nil, TableOptions{}); err != nil || height != 0 {
		t.Fatalf("empty height = %v %v", height, err)
	}
}
