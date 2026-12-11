package pdf

import (
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"unicode/utf16"
)

// ttfFont 是 PDF 嵌入所需的 TrueType 子集解析结果。
type ttfFont struct {
	source     []byte
	units      int
	ascent     int16
	descent    int16
	numGlyphs  int
	advances   []uint16
	cmap       map[rune]uint16
	postScript string
}

func parseTTF(data []byte) (*ttfFont, error) {
	if len(data) < 12 {
		return nil, errors.New("pdf: font too short")
	}
	version := binary.BigEndian.Uint32(data[:4])
	if version != 0x00010000 && version != 0x74727565 {
		return nil, fmt.Errorf("pdf: unsupported TrueType font version %#x (CFF/OTTO not supported)", version)
	}
	numTables := int(binary.BigEndian.Uint16(data[4:6]))
	if numTables <= 0 || len(data) < 12+numTables*16 {
		return nil, errors.New("pdf: invalid font table directory")
	}
	tables := map[string][]byte{}
	for i := 0; i < numTables; i++ {
		offset := 12 + i*16
		tag := string(data[offset : offset+4])
		tableOffset := int(binary.BigEndian.Uint32(data[offset+8:]))
		length := int(binary.BigEndian.Uint32(data[offset+12:]))
		if tableOffset < 0 || length < 0 || tableOffset+length > len(data) {
			return nil, fmt.Errorf("pdf: font table %q out of bounds", tag)
		}
		tables[tag] = data[tableOffset : tableOffset+length]
	}
	head := tables["head"]
	if len(head) < 54 {
		return nil, errors.New("pdf: missing head table")
	}
	units := int(binary.BigEndian.Uint16(head[18:20]))
	if units <= 0 {
		return nil, errors.New("pdf: font missing unitsPerEm")
	}
	maxp := tables["maxp"]
	if len(maxp) < 6 {
		return nil, errors.New("pdf: missing maxp table")
	}
	numGlyphs := int(binary.BigEndian.Uint16(maxp[4:6]))
	if numGlyphs <= 0 {
		return nil, errors.New("pdf: font has no glyphs")
	}
	font := &ttfFont{source: data, units: units, numGlyphs: numGlyphs, cmap: map[rune]uint16{},
		ascent: 800, descent: -200}
	if hhea := tables["hhea"]; len(hhea) >= 36 {
		font.ascent = int16(binary.BigEndian.Uint16(hhea[4:6]))
		font.descent = int16(binary.BigEndian.Uint16(hhea[6:8]))
	}
	font.parseAdvances(tables["hmtx"], tables["hhea"])
	font.cmap = parseCmap(tables["cmap"])
	font.postScript = parsePostScriptName(tables["name"])
	if font.postScript == "" {
		font.postScript = "RapidGoFont"
	}
	return font, nil
}

func (f *ttfFont) parseAdvances(hmtx, hhea []byte) {
	f.advances = make([]uint16, f.numGlyphs)
	if len(hmtx) < 4 || len(hhea) < 36 {
		for i := range f.advances {
			f.advances[i] = uint16(f.units / 2)
		}
		return
	}
	numMetrics := int(binary.BigEndian.Uint16(hhea[34:36]))
	if numMetrics <= 0 || numMetrics > f.numGlyphs {
		numMetrics = f.numGlyphs
	}
	var last uint16
	for i := 0; i < numMetrics && i*4+2 <= len(hmtx); i++ {
		last = binary.BigEndian.Uint16(hmtx[i*4:])
		f.advances[i] = last
	}
	for i := numMetrics; i < f.numGlyphs; i++ {
		f.advances[i] = last
	}
}

func parseCmap(cmap []byte) map[rune]uint16 {
	out := map[rune]uint16{}
	if len(cmap) < 4 {
		return out
	}
	count := int(binary.BigEndian.Uint16(cmap[2:4]))
	bestOffset := -1
	bestScore := -1
	for i := 0; i < count; i++ {
		offset := 4 + i*8
		if offset+8 > len(cmap) {
			break
		}
		platform := binary.BigEndian.Uint16(cmap[offset:])
		encoding := binary.BigEndian.Uint16(cmap[offset+2:])
		subOffset := int(binary.BigEndian.Uint32(cmap[offset+4:]))
		if subOffset < 0 || subOffset+4 > len(cmap) {
			continue
		}
		format := binary.BigEndian.Uint16(cmap[subOffset:])
		score := -1
		switch {
		case platform == 3 && encoding == 10 && format == 12:
			score = 100
		case platform == 3 && encoding == 1 && format == 4:
			score = 90
		case platform == 0 && (format == 12 || format == 4):
			score = 80
		case platform == 0 && format == 6:
			score = 70
		case platform == 0 && format == 0:
			score = 60
		}
		if score > bestScore {
			bestScore, bestOffset = score, subOffset
		}
	}
	if bestOffset < 0 {
		return out
	}
	switch binary.BigEndian.Uint16(cmap[bestOffset:]) {
	case 0:
		parseCmap0(cmap[bestOffset:], out)
	case 4:
		parseCmap4(cmap[bestOffset:], out)
	case 6:
		parseCmap6(cmap[bestOffset:], out)
	case 12:
		parseCmap12(cmap[bestOffset:], out)
	}
	return out
}

func parseCmap0(data []byte, out map[rune]uint16) {
	if len(data) < 262 {
		return
	}
	for r := 0; r < 256; r++ {
		if glyph := binary.BigEndian.Uint16(data[6+r*2:]); glyph != 0 {
			out[rune(r)] = glyph
		}
	}
}

func parseCmap4(data []byte, out map[rune]uint16) {
	if len(data) < 16 {
		return
	}
	segCount := int(binary.BigEndian.Uint16(data[6:8])) / 2
	if segCount <= 0 {
		return
	}
	endCodes := 14
	startCodes := endCodes + segCount*2 + 2
	deltas := startCodes + segCount*2
	rangeOffsets := deltas + segCount*2
	if rangeOffsets+segCount*2 > len(data) {
		return
	}
	for i := 0; i < segCount; i++ {
		end := binary.BigEndian.Uint16(data[endCodes+i*2:])
		start := binary.BigEndian.Uint16(data[startCodes+i*2:])
		delta := int16(binary.BigEndian.Uint16(data[deltas+i*2:]))
		rangeOffsetPos := rangeOffsets + i*2
		rangeOffset := int(binary.BigEndian.Uint16(data[rangeOffsetPos:]))
		if start > end {
			continue
		}
		for code := start; ; code++ {
			var glyph uint16
			if rangeOffset == 0 {
				glyph = uint16(int32(code) + int32(delta))
			} else {
				glyphPos := rangeOffsetPos + rangeOffset + int(code-start)*2
				if glyphPos+2 > len(data) {
					break
				}
				glyph = binary.BigEndian.Uint16(data[glyphPos:])
				if glyph != 0 {
					glyph = uint16(int32(glyph) + int32(delta))
				}
			}
			if glyph != 0 {
				out[rune(code)] = glyph
			}
			if code == end {
				break
			}
		}
	}
}

func parseCmap6(data []byte, out map[rune]uint16) {
	if len(data) < 10 {
		return
	}
	first := int(binary.BigEndian.Uint16(data[6:8]))
	count := int(binary.BigEndian.Uint16(data[8:10]))
	for i := 0; i < count; i++ {
		pos := 10 + i*2
		if pos+2 > len(data) {
			break
		}
		glyph := binary.BigEndian.Uint16(data[pos:])
		if glyph != 0 {
			out[rune(first+i)] = glyph
		}
	}
}

func parseCmap12(data []byte, out map[rune]uint16) {
	if len(data) < 16 {
		return
	}
	groups := int(binary.BigEndian.Uint32(data[12:16]))
	for i := 0; i < groups; i++ {
		pos := 16 + i*12
		if pos+12 > len(data) {
			break
		}
		start := binary.BigEndian.Uint32(data[pos:])
		end := binary.BigEndian.Uint32(data[pos+4:])
		glyph := binary.BigEndian.Uint32(data[pos+8:])
		if start > end || end-start > 1<<20 {
			continue
		}
		for code := start; code <= end; code++ {
			out[rune(code)] = uint16(glyph + (code - start))
		}
	}
}

func parsePostScriptName(name []byte) string {
	if len(name) < 6 {
		return ""
	}
	count := int(binary.BigEndian.Uint16(name[2:4]))
	stringOffset := int(binary.BigEndian.Uint16(name[4:6]))
	for i := 0; i < count; i++ {
		pos := 6 + i*12
		if pos+12 > len(name) {
			break
		}
		platform := binary.BigEndian.Uint16(name[pos:])
		encoding := binary.BigEndian.Uint16(name[pos+2:])
		nameID := binary.BigEndian.Uint16(name[pos+6:])
		length := int(binary.BigEndian.Uint16(name[pos+8:]))
		offset := int(binary.BigEndian.Uint16(name[pos+10:]))
		if nameID != 6 || stringOffset+offset+length > len(name) {
			continue
		}
		raw := name[stringOffset+offset : stringOffset+offset+length]
		switch {
		case platform == 3 || platform == 0:
			if len(raw)%2 != 0 {
				continue
			}
			units := make([]uint16, 0, len(raw)/2)
			for j := 0; j < len(raw); j += 2 {
				units = append(units, binary.BigEndian.Uint16(raw[j:]))
			}
			if value := strings.TrimSpace(string(utf16.Decode(units))); value != "" {
				return value
			}
		case platform == 1 && encoding == 0:
			if value := strings.TrimSpace(string(raw)); value != "" {
				return value
			}
		}
	}
	return ""
}
