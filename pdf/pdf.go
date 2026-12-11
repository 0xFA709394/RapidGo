package pdf

import (
	"bytes"
	"compress/zlib"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
	"strings"

	xfont "golang.org/x/image/font"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
)

const (
	// A4Width/A4Height 是 A4 页面尺寸（点）。
	A4Width  = 595.28
	A4Height = 841.89
)

// ErrNoPages 表示文档没有页面。
var ErrNoPages = errors.New("pdf: document has no pages")

// Document 是一个 PDF 文档。
type Document struct {
	width, height float64
	pages         []*Page
	fonts         []*Font
	fontNames     map[*Font]string
	images        []*Image
	imageNames    map[*Image]string
	title         string
	author        string
	subject       string
}

// New 创建 A4 PDF 文档。
func New() *Document { return NewWithSize(A4Width, A4Height) }

// NewWithSize 创建指定页面尺寸（点）的文档。
func NewWithSize(width, height float64) *Document {
	if width <= 0 || height <= 0 {
		width, height = A4Width, A4Height
	}
	return &Document{width: width, height: height, fontNames: map[*Font]string{}, imageNames: map[*Image]string{}}
}

// SetTitle 设置文档标题元数据。
func (d *Document) SetTitle(title string) { d.title = title }

// SetAuthor 设置作者元数据。
func (d *Document) SetAuthor(author string) { d.author = author }

// SetSubject 设置主题元数据。
func (d *Document) SetSubject(subject string) { d.subject = subject }

// AddPage 添加一页。
func (d *Document) AddPage() *Page {
	page := &Page{doc: d, width: d.width, height: d.height, fill: [3]float64{0, 0, 0}, stroke: [3]float64{0, 0, 0}, lineWidth: 1}
	d.pages = append(d.pages, page)
	return page
}

// PageCount 返回页数。
func (d *Document) PageCount() int { return len(d.pages) }

// Page 是 PDF 页面，坐标原点在左上角，y 向下。
type Page struct {
	doc       *Document
	width     float64
	height    float64
	content   bytes.Buffer
	fill      [3]float64
	stroke    [3]float64
	lineWidth float64
}

// Width 返回页面宽度（点）。
func (p *Page) Width() float64 { return p.width }

// Height 返回页面高度（点）。
func (p *Page) Height() float64 { return p.height }

// SetFillColor 设置填充色（0-1）。
func (p *Page) SetFillColor(r, g, b float64) {
	p.fill = [3]float64{clamp01(r), clamp01(g), clamp01(b)}
}

// SetStrokeColor 设置描边色（0-1）。
func (p *Page) SetStrokeColor(r, g, b float64) {
	p.stroke = [3]float64{clamp01(r), clamp01(g), clamp01(b)}
}

// SetLineWidth 设置线宽（点）。
func (p *Page) SetLineWidth(width float64) {
	if width > 0 {
		p.lineWidth = width
	}
}

// Text 在基线位置绘制单行文本；x/y 为左上角坐标（y 向下）。
func (p *Page) Text(font *Font, size, x, y float64, text string) error {
	if font == nil {
		return errors.New("pdf: nil font")
	}
	if size <= 0 {
		return errors.New("pdf: font size must be positive")
	}
	if strings.ContainsAny(text, "\r\n") {
		return errors.New("pdf: Text does not support newlines; use Paragraph")
	}
	if text == "" {
		return nil
	}
	name := p.doc.fontResource(font)
	encoded := font.encode(text)
	y = p.height - y
	fmt.Fprintf(&p.content, "BT\n/%s %.3f Tf\n1 0 0 1 %.3f %.3f Tm\n<%s> Tj\nET\n",
		name, size, x, y, fmt.Sprintf("%x", encoded))
	return nil
}

// Paragraph 从 top 开始绘制自动换行文本，返回文本块底部 y。lineHeight 为行距。
func (p *Page) Paragraph(font *Font, size, x, top, width, lineHeight float64, text string) (float64, error) {
	if font == nil {
		return top, errors.New("pdf: nil font")
	}
	if size <= 0 {
		return top, errors.New("pdf: font size must be positive")
	}
	if lineHeight <= 0 {
		lineHeight = size * 1.4
	}
	if width <= 0 {
		return top, errors.New("pdf: paragraph width must be positive")
	}
	lines := wrapText(font, size, text, width)
	if len(lines) == 0 {
		return top, nil
	}
	baseline := top + size
	for i, line := range lines {
		if err := p.Text(font, size, x, baseline+float64(i)*lineHeight, line); err != nil {
			return top, err
		}
	}
	return top + float64(len(lines))*lineHeight, nil
}

// Line 绘制线段；坐标原点左上角。
func (p *Page) Line(x1, y1, x2, y2 float64) {
	fmt.Fprintf(&p.content, "%.3f %.3f %.3f RG\n%.3f w\n%.3f %.3f m %.3f %.3f l S\n",
		p.stroke[0], p.stroke[1], p.stroke[2], p.lineWidth,
		x1, p.height-y1, x2, p.height-y2)
}

// Image 在指定矩形内绘制图片；x/y 为左上角，宽高会拉伸到目标矩形。
func (p *Page) Image(img *Image, x, y, width, height float64) error {
	if img == nil {
		return errors.New("pdf: nil image")
	}
	if width <= 0 || height <= 0 {
		return errors.New("pdf: image width/height must be positive")
	}
	name := p.doc.imageResource(img)
	pdfY := p.height - y - height
	fmt.Fprintf(&p.content, "q\n%.3f 0 0 %.3f %.3f %.3f cm\n/%s Do\nQ\n", width, height, x, pdfY, name)
	return nil
}

// Rect 绘制矩形；x/y 为左上角，fill 为 true 时填充，否则描边。
func (p *Page) Rect(x, y, width, height float64, fill bool) {
	y = p.height - y - height
	if fill {
		fmt.Fprintf(&p.content, "%.3f %.3f %.3f rg\n%.3f %.3f %.3f %.3f re f\n",
			p.fill[0], p.fill[1], p.fill[2], x, y, width, height)
		return
	}
	fmt.Fprintf(&p.content, "%.3f %.3f %.3f RG\n%.3f w\n%.3f %.3f %.3f %.3f re S\n",
		p.stroke[0], p.stroke[1], p.stroke[2], p.lineWidth, x, y, width, height)
}

// Write 输出 PDF。
func (d *Document) Write(w io.Writer) error {
	data, err := d.Bytes()
	if err != nil {
		return err
	}
	_, err = w.Write(data)
	return err
}

// Bytes 返回完整 PDF 字节。
func (d *Document) Bytes() ([]byte, error) {
	if len(d.pages) == 0 {
		return nil, ErrNoPages
	}
	writer := &objectWriter{objects: map[int][]byte{}}
	catalogID := writer.reserve()
	pagesID := writer.reserve()

	fontResources := make([]string, 0, len(d.fonts))
	for i, font := range d.fonts {
		name := fmt.Sprintf("F%d", i+1)
		ref, err := writeFont(writer, font)
		if err != nil {
			return nil, err
		}
		fontResources = append(fontResources, fmt.Sprintf("/%s %d 0 R", name, ref))
	}
	imageResources := make([]string, 0, len(d.images))
	for i, img := range d.images {
		name := fmt.Sprintf("Im%d", i+1)
		ref, err := writeImage(writer, img)
		if err != nil {
			return nil, err
		}
		imageResources = append(imageResources, fmt.Sprintf("/%s %d 0 R", name, ref))
	}
	resources := "<< "
	if len(fontResources) > 0 {
		resources += "/Font << " + strings.Join(fontResources, " ") + " >> "
	}
	if len(imageResources) > 0 {
		resources += "/XObject << " + strings.Join(imageResources, " ") + " >> "
	}
	resources += ">>"

	kids := make([]string, 0, len(d.pages))
	for _, page := range d.pages {
		contentID := writer.add(streamObject(page.content.Bytes(), ""))
		pageDict := fmt.Sprintf("<< /Type /Page /Parent %d 0 R /MediaBox [0 0 %.3f %.3f] /Resources %s /Contents %d 0 R >>",
			pagesID, page.width, page.height, resources, contentID)
		kids = append(kids, fmt.Sprintf("%d 0 R", writer.add([]byte(pageDict))))
	}
	writer.set(pagesID, []byte(fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), len(kids))))
	writer.set(catalogID, []byte(fmt.Sprintf("<< /Type /Catalog /Pages %d 0 R >>", pagesID)))

	infoID := 0
	if d.title != "" || d.author != "" || d.subject != "" {
		infoID = writer.add([]byte(fmt.Sprintf("<< /Title (%s) /Author (%s) /Subject (%s) /Creator (RapidGo) /Producer (RapidGo PDF) >>",
			pdfString(d.title), pdfString(d.author), pdfString(d.subject))))
	}
	return writer.bytes(catalogID, infoID)
}

func (d *Document) imageResource(img *Image) string {
	if name, ok := d.imageNames[img]; ok {
		return name
	}
	d.images = append(d.images, img)
	name := fmt.Sprintf("Im%d", len(d.images))
	d.imageNames[img] = name
	return name
}

func (d *Document) fontResource(font *Font) string {
	if name, ok := d.fontNames[font]; ok {
		return name
	}
	d.fonts = append(d.fonts, font)
	name := fmt.Sprintf("F%d", len(d.fonts))
	d.fontNames[font] = name
	return name
}

func writeFont(writer *objectWriter, font *Font) (int, error) {
	if font == nil {
		return 0, errors.New("pdf: nil font")
	}
	fileID := writer.add(streamObject(font.source, fmt.Sprintf("/Length1 %d", len(font.source))))
	var buf sfnt.Buffer
	ascent, descent := 800.0, -200.0
	if metrics, err := font.face.Metrics(&buf, fixed.I(font.units), xfont.HintingNone); err == nil {
		ascent = float64(metrics.Ascent) / 64 * 1000 / float64(font.units)
		descent = float64(metrics.Descent) / 64 * 1000 / float64(font.units)
	}
	descriptorID := writer.add([]byte(fmt.Sprintf(
		"<< /Type /FontDescriptor /FontName /%s /Flags 32 /FontBBox [-500 %.3f 1500 %.3f] /ItalicAngle 0 /Ascent %.3f /Descent %.3f /CapHeight %.3f /StemV 80 /FontFile2 %d 0 R >>",
		font.base, descent, ascent, ascent, descent, ascent*0.7, fileID)))

	glyphs := make([]int, 0, len(font.used))
	for glyph := range font.used {
		glyphs = append(glyphs, int(glyph))
	}
	sort.Ints(glyphs)
	var widths strings.Builder
	for _, glyph := range glyphs {
		fmt.Fprintf(&widths, "%d [%d] ", glyph, font.advanceUnits(sfnt.GlyphIndex(glyph)))
	}
	cidID := writer.add([]byte(fmt.Sprintf(
		"<< /Type /Font /Subtype /CIDFontType2 /BaseFont /%s /CIDSystemInfo << /Registry (Adobe) /Ordering (Identity) /Supplement 0 >> /FontDescriptor %d 0 R /DW 1000 /W [%s] /CIDToGIDMap /Identity >>",
		font.base, descriptorID, strings.TrimSpace(widths.String()))))

	toUnicodeID := writer.add(streamObject([]byte(toUnicodeCMap(font)), ""))
	type0ID := writer.add([]byte(fmt.Sprintf(
		"<< /Type /Font /Subtype /Type0 /BaseFont /%s /Encoding /Identity-H /DescendantFonts [%d 0 R] /ToUnicode %d 0 R >>",
		font.base, cidID, toUnicodeID)))
	return type0ID, nil
}

func writeImage(writer *objectWriter, img *Image) (int, error) {
	if img == nil {
		return 0, errors.New("pdf: nil image")
	}
	if img.format == "jpeg" {
		decode := ""
		if img.decode {
			decode = " /Decode [1 0 1 0 1 0 1 0]"
		}
		dict := fmt.Sprintf("/Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace %s /BitsPerComponent 8 /Filter /DCTDecode%s",
			img.width, img.height, img.colorSpace, decode)
		return writer.add(rawStreamObject(img.raw, dict)), nil
	}
	dict := fmt.Sprintf("/Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace /DeviceRGB /BitsPerComponent 8", img.width, img.height)
	if img.alpha != nil {
		alphaID := writer.add(rawStreamObject(deflate(img.alpha), fmt.Sprintf("/Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace /DeviceGray /BitsPerComponent 8 /Filter /FlateDecode", img.width, img.height)))
		dict += fmt.Sprintf(" /SMask %d 0 R", alphaID)
	}
	dict += " /Filter /FlateDecode"
	return writer.add(rawStreamObject(deflate(img.rgb), dict)), nil
}

func rawStreamObject(data []byte, dict string) []byte {
	var out bytes.Buffer
	fmt.Fprintf(&out, "<< %s /Length %d >>\nstream\n", strings.TrimSpace(dict), len(data))
	out.Write(data)
	out.WriteString("\nendstream")
	return out.Bytes()
}

func toUnicodeCMap(font *Font) string {
	glyphs := make([]int, 0, len(font.used))
	for glyph := range font.used {
		glyphs = append(glyphs, int(glyph))
	}
	sort.Ints(glyphs)
	var out strings.Builder
	out.WriteString("/CIDInit /ProcSet findresource begin\n12 dict begin\nbegincmap\n")
	out.WriteString("/CIDSystemInfo << /Registry (Adobe) /Ordering (UCS) /Supplement 0 >> def\n")
	out.WriteString("/CMapName /Adobe-Identity-UCS def\n/CMapType 2 def\n")
	out.WriteString("1 begincodespacerange\n<0000> <FFFF>\nendcodespacerange\n")
	const block = 100
	for start := 0; start < len(glyphs); start += block {
		end := start + block
		if end > len(glyphs) {
			end = len(glyphs)
		}
		fmt.Fprintf(&out, "%d beginbfchar\n", end-start)
		for _, glyph := range glyphs[start:end] {
			fmt.Fprintf(&out, "<%04X> <%s>\n", glyph, utf16Hex(font.used[sfnt.GlyphIndex(glyph)]))
		}
		out.WriteString("endbfchar\n")
	}
	out.WriteString("endcmap\nCMapName currentdict /CMap defineresource pop\nend\nend\n")
	return out.String()
}

func utf16Hex(r rune) string {
	if r <= 0xFFFF {
		return fmt.Sprintf("%04X", r)
	}
	r -= 0x10000
	high := 0xD800 + (r >> 10)
	low := 0xDC00 + (r & 0x3FF)
	return fmt.Sprintf("%04X%04X", high, low)
}

func wrapText(font *Font, size float64, text string, width float64) []string {
	var lines []string
	var current []rune
	var currentWidth float64
	lastSpace := -1
	flush := func() {
		if len(current) > 0 {
			lines = append(lines, string(current))
		}
		current = nil
		currentWidth = 0
		lastSpace = -1
	}
	for _, r := range text {
		if r == '\n' {
			flush()
			continue
		}
		if r == '\r' {
			continue
		}
		advance := font.advance(font.glyph(r), size)
		if currentWidth+advance > width && len(current) > 0 {
			if lastSpace > 0 && lastSpace < len(current) {
				lines = append(lines, string(current[:lastSpace]))
				rest := append([]rune(nil), current[lastSpace+1:]...)
				current = rest
				currentWidth = font.measure(string(rest), size)
				lastSpace = -1
			} else {
				flush()
			}
		}
		if r == ' ' {
			lastSpace = len(current)
		}
		current = append(current, r)
		currentWidth += advance
	}
	flush()
	return lines
}

func clamp01(v float64) float64 { return math.Max(0, math.Min(1, v)) }

func pdfString(value string) string {
	value = strings.ReplaceAll(value, `\`, `\\`)
	value = strings.ReplaceAll(value, "(", `\(`)
	value = strings.ReplaceAll(value, ")", `\)`)
	return value
}

type objectWriter struct {
	objects map[int][]byte
	next    int
}

func (w *objectWriter) reserve() int {
	w.next++
	w.objects[w.next] = nil
	return w.next
}

func (w *objectWriter) add(data []byte) int {
	id := w.reserve()
	w.objects[id] = append([]byte(nil), data...)
	return id
}

func (w *objectWriter) set(id int, data []byte) { w.objects[id] = data }

func (w *objectWriter) bytes(root, info int) ([]byte, error) {
	var out bytes.Buffer
	out.WriteString("%PDF-1.7\n%\xE2\xE3\xCF\xD3\n")
	offsets := make([]int, w.next+1)
	for id := 1; id <= w.next; id++ {
		object, ok := w.objects[id]
		if !ok || object == nil {
			return nil, fmt.Errorf("pdf: object %d missing", id)
		}
		offsets[id] = out.Len()
		fmt.Fprintf(&out, "%d 0 obj\n", id)
		out.Write(object)
		out.WriteString("\nendobj\n")
	}
	xref := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n0000000000 65535 f \n", w.next+1)
	for id := 1; id <= w.next; id++ {
		fmt.Fprintf(&out, "%010d 00000 n \n", offsets[id])
	}
	fmt.Fprintf(&out, "trailer\n<< /Size %d /Root %d 0 R", w.next+1, root)
	if info > 0 {
		fmt.Fprintf(&out, " /Info %d 0 R", info)
	}
	fmt.Fprintf(&out, " >>\nstartxref\n%d\n%%%%EOF\n", xref)
	return out.Bytes(), nil
}

func streamObject(data []byte, extra string) []byte {
	var compressed bytes.Buffer
	zw := zlib.NewWriter(&compressed)
	_, _ = zw.Write(data)
	_ = zw.Close()
	var out bytes.Buffer
	fmt.Fprintf(&out, "<< /Length %d /Filter /FlateDecode", compressed.Len())
	if strings.TrimSpace(extra) != "" {
		fmt.Fprintf(&out, " %s", strings.TrimSpace(extra))
	}
	out.WriteString(" >>\nstream\n")
	out.Write(compressed.Bytes())
	out.WriteString("\nendstream")
	return out.Bytes()
}
