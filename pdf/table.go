package pdf

import (
	"errors"
)

// TableOptions 配置 PDF 表格。
type TableOptions struct {
	FontSize     float64
	LineHeight   float64
	Padding      float64
	HeaderRows   int
	MinRowHeight float64
	HeaderFill   [3]float64
	BorderColor  [3]float64
	BorderWidth  float64
}

type tableLayout struct {
	opts       TableOptions
	rowHeights []float64
	cellLines  [][][]string
	totalWidth float64
}

func layoutTable(font *Font, widths []float64, rows [][]string, opts TableOptions) (*tableLayout, error) {
	if font == nil {
		return nil, errors.New("pdf: nil font")
	}
	if len(widths) == 0 {
		return nil, errors.New("pdf: table columns required")
	}
	if opts.FontSize <= 0 {
		opts.FontSize = 10
	}
	if opts.LineHeight <= 0 {
		opts.LineHeight = opts.FontSize * 1.4
	}
	if opts.Padding < 0 {
		return nil, errors.New("pdf: table padding must not be negative")
	}
	if opts.BorderWidth <= 0 {
		opts.BorderWidth = 0.5
	}
	if opts.HeaderRows < 0 {
		return nil, errors.New("pdf: table header rows must not be negative")
	}
	if opts.HeaderRows > len(rows) {
		opts.HeaderRows = len(rows)
	}
	if opts.HeaderFill == ([3]float64{}) {
		opts.HeaderFill = [3]float64{0.92, 0.92, 0.92}
	}
	if opts.BorderColor == ([3]float64{}) {
		opts.BorderColor = [3]float64{0.7, 0.7, 0.7}
	}
	var totalWidth float64
	for _, width := range widths {
		if width <= 0 {
			return nil, errors.New("pdf: table column width must be positive")
		}
		if width <= 2*opts.Padding {
			return nil, errors.New("pdf: table column too narrow for padding")
		}
		totalWidth += width
	}
	layout := &tableLayout{opts: opts, rowHeights: make([]float64, len(rows)),
		cellLines: make([][][]string, len(rows)), totalWidth: totalWidth}
	for rowIndex, row := range rows {
		linesByColumn := make([][]string, len(widths))
		maxLines := 1
		for column := range widths {
			text := ""
			if column < len(row) {
				text = row[column]
			}
			lines := wrapText(font, opts.FontSize, text, widths[column]-2*opts.Padding)
			if len(lines) > maxLines {
				maxLines = len(lines)
			}
			linesByColumn[column] = lines
		}
		height := 2*opts.Padding + float64(maxLines)*opts.LineHeight
		if height < opts.MinRowHeight {
			height = opts.MinRowHeight
		}
		layout.rowHeights[rowIndex] = height
		layout.cellLines[rowIndex] = linesByColumn
	}
	return layout, nil
}

// TableHeight 返回表格高度（不含 x/y），便于分页布局。
func TableHeight(font *Font, widths []float64, rows [][]string, opts TableOptions) (float64, error) {
	if len(rows) == 0 {
		if font == nil {
			return 0, errors.New("pdf: nil font")
		}
		if len(widths) == 0 {
			return 0, errors.New("pdf: table columns required")
		}
		return 0, nil
	}
	layout, err := layoutTable(font, widths, rows, opts)
	if err != nil {
		return 0, err
	}
	var total float64
	for _, height := range layout.rowHeights {
		total += height
	}
	return total, nil
}

// Table 绘制表格（不自动分页），返回表格底部 y。
// widths 为各列绝对宽度；rows 中缺失单元格按空处理，多余列忽略。
func (p *Page) Table(font *Font, x, top float64, widths []float64, rows [][]string, opts TableOptions) (float64, error) {
	if len(rows) == 0 {
		return top, errors.New("pdf: table rows required")
	}
	layout, err := layoutTable(font, widths, rows, opts)
	if err != nil {
		return top, err
	}
	opts = layout.opts
	rowHeights := layout.rowHeights
	cellLines := layout.cellLines
	totalWidth := layout.totalWidth

	oldFill, oldStroke, oldWidth := p.fill, p.stroke, p.lineWidth
	defer func() { p.fill, p.stroke, p.lineWidth = oldFill, oldStroke, oldWidth }()

	if opts.HeaderRows > 0 {
		p.fill = opts.HeaderFill
		y := top
		for row := 0; row < opts.HeaderRows; row++ {
			p.Rect(x, y, totalWidth, rowHeights[row], true)
			y += rowHeights[row]
		}
	}

	p.stroke = opts.BorderColor
	p.lineWidth = opts.BorderWidth
	xPositions := make([]float64, len(widths)+1)
	xPositions[0] = x
	for i, width := range widths {
		xPositions[i+1] = xPositions[i] + width
	}
	yPositions := make([]float64, len(rows)+1)
	yPositions[0] = top
	for row, height := range rowHeights {
		yPositions[row+1] = yPositions[row] + height
	}
	for _, y := range yPositions {
		p.Line(x, y, x+totalWidth, y)
	}
	for _, columnX := range xPositions {
		p.Line(columnX, top, columnX, yPositions[len(yPositions)-1])
	}

	for row, linesByColumn := range cellLines {
		y := yPositions[row] + opts.Padding + opts.FontSize
		for column, lines := range linesByColumn {
			for lineIndex, line := range lines {
				if line == "" {
					continue
				}
				if err := p.Text(font, opts.FontSize, xPositions[column]+opts.Padding,
					y+float64(lineIndex)*opts.LineHeight, line); err != nil {
					return top, err
				}
			}
		}
	}
	return yPositions[len(yPositions)-1], nil
}
