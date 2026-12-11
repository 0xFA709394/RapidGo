// Package pdf 是零外部服务依赖的 PDF 生成器：页面、文本、段落换行、线条/矩形、
// TrueType 字体嵌入（支持中文等 Unicode 字形）与标准 PDF 交叉引用表。
package pdf

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"os"
	"strings"
)

// Font 是嵌入 PDF 的 TrueType 字体。
type Font struct {
	ttf    *ttfFont
	source []byte
	base   string
	units  int
	used   map[uint16]rune
	widths map[uint16]int
}

// LoadFont 解析 TrueType 字体数据；支持中文等 Unicode 字形（需字体本身包含）。
func LoadFont(data []byte) (*Font, error) {
	if len(data) == 0 {
		return nil, errors.New("pdf: empty font data")
	}
	face, err := parseTTF(data)
	if err != nil {
		return nil, fmt.Errorf("pdf: parse font: %w", err)
	}
	units := face.units
	if units <= 0 {
		return nil, errors.New("pdf: font missing unitsPerEm")
	}
	name := strings.TrimSpace(face.postScript)
	if name == "" {
		name = "RapidGoFont"
	}
	sum := sha256.Sum256(data)
	base := sanitizeFontName(name) + "-" + hex.EncodeToString(sum[:3])
	return &Font{
		ttf: face, source: append([]byte(nil), data...), base: base, units: units,
		used: map[uint16]rune{}, widths: map[uint16]int{},
	}, nil
}

// LoadFontFile 从文件加载 TrueType 字体。
func LoadFontFile(path string) (*Font, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("pdf: read font: %w", err)
	}
	return LoadFont(data)
}

// BaseName 返回用于 PDF `/BaseFont` 的唯一名称。
func (f *Font) BaseName() string { return f.base }

// UnitsPerEm 返回字体 em 单位。
func (f *Font) UnitsPerEm() int { return f.units }

func (f *Font) glyph(r rune) uint16 {
	if f == nil || f.ttf == nil {
		return 0
	}
	return f.ttf.cmap[r]
}

// advanceUnits 返回字形在 1000 单位 em 下的宽度。
func (f *Font) advanceUnits(glyph uint16) int {
	if width, ok := f.widths[glyph]; ok {
		return width
	}
	width := 1000
	if f.ttf != nil && int(glyph) < len(f.ttf.advances) {
		width = int(math.Round(float64(f.ttf.advances[glyph]) * 1000.0 / float64(f.units)))
	}
	f.widths[glyph] = width
	return width
}

func (f *Font) ascent1000() float64 {
	if f == nil || f.ttf == nil || f.units <= 0 {
		return 800
	}
	return float64(f.ttf.ascent) * 1000 / float64(f.units)
}

func (f *Font) descent1000() float64 {
	if f == nil || f.ttf == nil || f.units <= 0 {
		return -200
	}
	return float64(f.ttf.descent) * 1000 / float64(f.units)
}

func (f *Font) advance(glyph uint16, size float64) float64 {
	return float64(f.advanceUnits(glyph)) * size / 1000.0
}

func (f *Font) encode(text string) string {
	var out strings.Builder
	for _, r := range text {
		glyph := f.glyph(r)
		f.used[glyph] = r
		out.WriteByte(byte(glyph >> 8))
		out.WriteByte(byte(glyph))
	}
	return out.String()
}

func (f *Font) measure(text string, size float64) float64 {
	var width float64
	for _, r := range text {
		width += f.advance(f.glyph(r), size)
	}
	return width
}

func sanitizeFontName(name string) string {
	var out strings.Builder
	for _, r := range name {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
			out.WriteRune(r)
		}
	}
	if out.Len() == 0 {
		return "RapidGoFont"
	}
	return out.String()
}
