package pdf

import (
	"errors"
	"fmt"
)

// FlowOptions 配置自动分页的流式排版。
type FlowOptions struct {
	Font       *Font
	FontSize   float64
	LineHeight float64

	// 页边距；Width 为内容宽度，0 时取页面宽度 - Left - Right。
	Left, Right, Top, Bottom float64
	Width                    float64

	Header func(*Page) error
	Footer func(*Page, int) error
}

// Flow 按顺序排版段落/表格，空间不足时自动新建页面。
type Flow struct {
	doc    *Document
	opts   FlowOptions
	page   *Page
	y      float64
	number int
}

// NewFlow 创建流式排版器并添加第一页。
func NewFlow(doc *Document, opts FlowOptions) (*Flow, error) {
	if doc == nil {
		return nil, errors.New("pdf: nil document")
	}
	if opts.Font == nil {
		return nil, errors.New("pdf: flow font required")
	}
	if opts.FontSize <= 0 {
		opts.FontSize = 10
	}
	if opts.LineHeight <= 0 {
		opts.LineHeight = opts.FontSize * 1.4
	}
	if opts.Left < 0 || opts.Right < 0 || opts.Top < 0 || opts.Bottom < 0 {
		return nil, errors.New("pdf: flow margins must not be negative")
	}
	if opts.Left == 0 && opts.Right == 0 && opts.Top == 0 && opts.Bottom == 0 {
		opts.Left, opts.Right, opts.Top, opts.Bottom = 50, 50, 50, 50
	}
	if opts.Width <= 0 {
		opts.Width = doc.width - opts.Left - opts.Right
	}
	if opts.Width <= 0 {
		return nil, errors.New("pdf: flow width must be positive")
	}
	flow := &Flow{doc: doc, opts: opts, number: 1, page: doc.AddPage(), y: opts.Top}
	if flow.opts.Header != nil {
		if err := flow.opts.Header(flow.page); err != nil {
			return nil, err
		}
	}
	return flow, nil
}

// Page 返回当前页。
func (f *Flow) Page() *Page { return f.page }

// Y 返回当前内容 y（下一页内容起点）。
func (f *Flow) Y() float64 { return f.y }

// NewPage 结束当前页并新建一页；调用 Footer/Header 回调。
func (f *Flow) NewPage() error {
	if f.opts.Footer != nil {
		if err := f.opts.Footer(f.page, f.number); err != nil {
			return err
		}
	}
	f.page = f.doc.AddPage()
	f.number++
	f.y = f.opts.Top
	if f.opts.Header != nil {
		if err := f.opts.Header(f.page); err != nil {
			return err
		}
	}
	return nil
}

func (f *Flow) usableHeight() float64 {
	return f.page.height - f.opts.Bottom - f.opts.Top
}

func (f *Flow) ensure(height float64) error {
	if height > f.usableHeight() {
		return fmt.Errorf("pdf: flow block height %.2f exceeds page content height", height)
	}
	if f.y+height <= f.page.height-f.opts.Bottom {
		return nil
	}
	return f.NewPage()
}

// Paragraph 排版一段自动换行文本，跨页时自动新建页面。
func (f *Flow) Paragraph(text string) error {
	lines := wrapText(f.opts.Font, f.opts.FontSize, text, f.opts.Width)
	for _, line := range lines {
		if err := f.ensure(f.opts.LineHeight); err != nil {
			return err
		}
		if line != "" {
			if err := f.page.Text(f.opts.Font, f.opts.FontSize, f.opts.Left, f.y+f.opts.FontSize, line); err != nil {
				return err
			}
		}
		f.y += f.opts.LineHeight
	}
	return nil
}

// Table 排版自动跨页表格；HeaderRows 指定的表头会在每页重复。
func (f *Flow) Table(widths []float64, rows [][]string, opts TableOptions) error {
	if len(widths) == 0 {
		return errors.New("pdf: table columns required")
	}
	if len(rows) == 0 {
		return nil
	}
	if opts.FontSize <= 0 {
		opts.FontSize = f.opts.FontSize
	}
	if opts.LineHeight <= 0 {
		opts.LineHeight = f.opts.LineHeight
	}
	headerRows := opts.HeaderRows
	if headerRows > len(rows) {
		headerRows = len(rows)
	}
	header := rows[:headerRows]
	data := rows[headerRows:]
	headerHeight, err := TableHeight(f.opts.Font, widths, header, opts)
	if err != nil {
		return err
	}
	if headerHeight > f.usableHeight() {
		return errors.New("pdf: table header exceeds page height")
	}

	for {
		if err := f.ensure(headerHeight); err != nil {
			return err
		}
		available := f.page.height - f.opts.Bottom - f.y
		count := 0
		used := 0.0
		for _, row := range data {
			rowHeight, err := TableHeight(f.opts.Font, widths, [][]string{row}, TableOptions{
				FontSize: opts.FontSize, LineHeight: opts.LineHeight, Padding: opts.Padding,
				HeaderRows: 0, MinRowHeight: opts.MinRowHeight,
				HeaderFill: opts.HeaderFill, BorderColor: opts.BorderColor, BorderWidth: opts.BorderWidth,
			})
			if err != nil {
				return err
			}
			if used+rowHeight > available-headerHeight && count > 0 {
				break
			}
			if used+rowHeight > available-headerHeight && count == 0 {
				if f.y > f.opts.Top {
					if err := f.NewPage(); err != nil {
						return err
					}
					available = f.page.height - f.opts.Bottom - f.y
					continue
				}
				return errors.New("pdf: table row exceeds page height")
			}
			used += rowHeight
			count++
		}
		chunk := append(append([][]string(nil), header...), data[:count]...)
		if len(chunk) > 0 {
			options := opts
			options.HeaderRows = headerRows
			bottom, err := f.page.Table(f.opts.Font, f.opts.Left, f.y, widths, chunk, options)
			if err != nil {
				return err
			}
			f.y = bottom
		}
		data = data[count:]
		if len(data) == 0 {
			return nil
		}
		if err := f.NewPage(); err != nil {
			return err
		}
	}
}
