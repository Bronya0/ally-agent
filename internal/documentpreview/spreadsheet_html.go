// SPDX-License-Identifier: GPL-3.0-only
package documentpreview

import (
	"context"
	"errors"
	"fmt"
	"html"
	"strconv"
	"strings"

	"ally-dev/locales"
)

// One tab strip and one scrollable sheet at a time. Radio controls provide
// native keyboard navigation without script, a bridge or per-sheet WebViews.
const sheetPage = `<!doctype html><html><head><meta charset="utf-8">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'">
<style>
*{box-sizing:border-box}
body{margin:0;background:#f6f8fa;color:#1a2024;font:14px system-ui,sans-serif}
main{display:flex;align-items:flex-start;overflow-x:auto;height:43px;gap:3px;padding:0 5px}
input{width:1px;flex:none;margin:0 -1px 0 0;opacity:0}
label{height:34px;line-height:32px;flex:none;cursor:pointer;padding:0 14px;border-bottom:2px solid transparent;white-space:pre}
label:hover{background:#ebf3f1}
input:checked+label{color:#126943;background:white;border-color:#178857;font-weight:600}
input:focus-visible+label{outline:2px solid #2176c7;outline-offset:-2px}
section{display:none;position:fixed;inset:43px 0 0;overflow:auto;border-top:1px solid #cad3d6}
input:checked+label+section{display:block}
section:focus-visible{outline:2px solid #2176c7;outline-offset:-2px}
aside{display:none;position:sticky;top:0;left:0;padding:5px 10px;color:#774606;background:#fff0ce;font-size:12px}
.clipped{display:block;height:30px;line-height:20px;white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
.clipped+main section{top:73px}
table{table-layout:fixed;border-collapse:separate;border-spacing:0;background:white;color:black;font:11pt Calibri,Arial,sans-serif}
th,td{height:21px;border:0 solid #dfe3e6;border-width:0 1px 1px 0}
th{position:sticky;left:0;background:#eef2f4;color:#526069;font:12px system-ui,sans-serif;z-index:1}
thead th{top:0;left:auto;z-index:2}
thead th:first-child{left:0;z-index:3}
td{padding:1px 3px;overflow:hidden;white-space:pre;vertical-align:bottom}
td.num{text-align:right}
`

func (b *workbook) render(a *archive) (string, error) {
	var out strings.Builder
	out.WriteString(sheetPage)
	for i, style := range b.styles {
		if style.css != "" {
			fmt.Fprintf(&out, "td.s%d{%s}\n", i, style.css)
		}
	}
	out.WriteString("</style></head><body><main>")
	cellsLeft, bytesLeft := maxSheetCells, maxTextBytes
	selected := 0
	for i, ref := range b.sheets {
		if a.ctx.Err() != nil {
			return "", a.ctx.Err()
		}
		if cellsLeft == 0 || bytesLeft <= 0 || a.remaining <= 0 {
			if i == 0 {
				return "", ErrLimit
			}
			b.clipped = true
			break
		}
		s, err := b.readSheet(a, ref.part, cellsLeft)
		if errors.Is(err, ErrLimit) && i > 0 {
			b.clipped = true
			break
		}
		if err != nil {
			return "", err
		}
		if ref.active {
			selected = i
		}
		name := html.EscapeString(ref.name)
		fmt.Fprintf(&out, `<input type="radio" name="s" id="s%d"><label for="s%d">%s</label><section tabindex="0" aria-label="%s">`, i, i, name, name)
		if err := b.table(a.ctx, &out, s, &cellsLeft, &bytesLeft); err != nil {
			return "", err
		}
		out.WriteString("</section>")
		b.clipped = b.clipped || s.clipped
	}
	out.WriteString("</main></body></html>")
	page := strings.Replace(out.String(), fmt.Sprintf(`id="s%d"`, selected), fmt.Sprintf(`id="s%d" checked`, selected), 1)
	if b.clipped {
		notice := html.EscapeString(locales.Text("预览内容已截断，可用“系统打开”查看完整文档。"))
		banner := `<aside class="clipped" title="` + notice + `">` + notice + `</aside>`
		page = strings.Replace(page, "<main>", banner+`<main>`, 1)
	}
	return page, nil
}

// Zero spans are covered cells. Ignore intersecting or excessive merges rather
// than letting repeated ranges turn a small preview into quadratic work.
func (s *worksheet) spans() map[cellPosition]cellPosition {
	spans := make(map[cellPosition]cellPosition)
	budget := maxSheetCells * 2
	for _, m := range s.merges {
		first, last := m.first, m.last
		last.row = min(last.row, s.rows)
		if first.row > last.row || s.widths[first.col] < 0 || s.heights[first.row] < 0 {
			continue
		}
		budget -= (last.row - first.row + 1) * (last.col - first.col + 1)
		if budget < 0 {
			s.clipped = true
			break
		}
		var span cellPosition
		var covered []cellPosition
		overlap := false
		for r := first.row; r <= last.row; r++ {
			if s.heights[r] < 0 {
				continue
			}
			span.row++
			for c := first.col; c <= last.col; c++ {
				if s.widths[c] < 0 {
					continue
				}
				if r == first.row {
					span.col++
				}
				p := cellPosition{r, c}
				if _, ok := spans[p]; ok {
					overlap = true
				}
				covered = append(covered, p)
			}
		}
		if overlap {
			s.clipped = true
			continue
		}
		for _, p := range covered {
			spans[p] = cellPosition{}
		}
		spans[first] = span
	}
	return spans
}

func columnLabel(col int) string {
	name := ""
	for col > 0 {
		col--
		name = string(rune('A'+col%26)) + name
		col /= 26
	}
	return name
}

func (b *workbook) table(ctx context.Context, out *strings.Builder, s *worksheet, cellsLeft, bytesLeft *int) error {
	s.rows, s.cols = max(1, s.rows), max(1, s.cols)
	if limit := *cellsLeft / s.cols; s.rows > limit {
		s.rows = limit
		s.clipped = true
	}
	*cellsLeft -= s.rows * s.cols
	spans := s.spans()
	width := 48
	var cols, headers strings.Builder
	for c := 1; c <= s.cols; c++ {
		if s.widths[c] < 0 {
			continue
		}
		w := 90
		if s.widths[c] > 0 {
			w = int(min(800, max(12, s.widths[c]*7+5)))
		}
		width += w
		fmt.Fprintf(&cols, `<col style="width:%dpx">`, w)
		headers.WriteString(`<th scope="col">` + columnLabel(c) + "</th>")
	}
	fmt.Fprintf(out, `<table style="width:%dpx"><colgroup><col style="width:48px">%s</colgroup><thead><tr><th></th>%s</tr></thead><tbody>`, width, cols.String(), headers.String())
	for r := 1; r <= s.rows; r++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		if s.heights[r] < 0 {
			continue
		}
		if *bytesLeft <= 0 {
			s.clipped = true
			break
		}
		if h := s.heights[r]; h > 0 {
			fmt.Fprintf(out, `<tr style="height:%gpt">`, min(h, 420))
		} else {
			out.WriteString("<tr>")
		}
		fmt.Fprintf(out, `<th scope="row">%d</th>`, r)
		for c := 1; c <= s.cols; c++ {
			if s.widths[c] < 0 {
				continue
			}
			p := cellPosition{r, c}
			span, merged := spans[p]
			if merged && span.row == 0 {
				continue
			}
			cell, exists := s.cells[p]
			out.WriteString("<td")
			if span.row > 1 {
				fmt.Fprintf(out, ` rowspan="%d"`, span.row)
			}
			if span.col > 1 {
				fmt.Fprintf(out, ` colspan="%d"`, span.col)
			}
			if exists {
				text := cell.text
				class := "s" + strconv.Itoa(cell.style)
				if cell.number {
					class = "num " + class
				}
				if cell.style < len(b.styles) {
					format := b.styles[cell.style].format
					if cell.number {
						text = sheetNumber(text, format, b.date1904)
					} else if format == ";;;" {
						// Excel's hide-all format applies to text as well as numbers.
						text = ""
					}
				}
				out.WriteString(` class="` + class + `">`)
				*bytesLeft -= len(text)
				if *bytesLeft < 0 {
					out.WriteString("…")
					s.clipped = true
				} else {
					out.WriteString(html.EscapeString(text))
				}
			} else {
				out.WriteByte('>')
			}
			out.WriteString("</td>")
		}
		out.WriteString("</tr>")
	}
	out.WriteString("</tbody></table>")
	return nil
}
