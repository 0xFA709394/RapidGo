package pdf

import (
	"os"
	"strings"
	"testing"
)

func TestParseTrueTypeFont(t *testing.T) {
	data, err := os.ReadFile("testdata/goregular.ttf")
	if err != nil {
		t.Fatal(err)
	}
	font, err := LoadFont(data)
	if err != nil {
		t.Fatal(err)
	}
	if font.UnitsPerEm() <= 0 || font.BaseName() == "" {
		t.Fatalf("font = units %d base %q", font.UnitsPerEm(), font.BaseName())
	}
	if glyph := font.glyph('A'); glyph == 0 {
		t.Fatal("missing A glyph")
	}
	if width := font.advanceUnits(font.glyph('A')); width <= 0 {
		t.Fatalf("advance = %d", width)
	}
	if font.ascent1000() <= 0 || font.descent1000() >= 0 {
		t.Fatalf("metrics ascent=%v descent=%v", font.ascent1000(), font.descent1000())
	}
	if !strings.HasPrefix(font.BaseName(), "Go") {
		t.Fatalf("base name = %q", font.BaseName())
	}
}

func TestParseTrueTypeRejectsInvalid(t *testing.T) {
	cases := [][]byte{
		nil,
		[]byte("not a font"),
		append([]byte("OTTO"), make([]byte, 12)...),
	}
	for _, data := range cases {
		if _, err := LoadFont(data); err == nil {
			t.Fatalf("expected parse error for %d bytes", len(data))
		}
	}
}
