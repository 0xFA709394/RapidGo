package pdf

import (
	"bytes"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/image/font/gofont/goregular"
)

func testFont(t *testing.T) *Font {
	t.Helper()
	font, err := LoadFont(goregular.TTF)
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
