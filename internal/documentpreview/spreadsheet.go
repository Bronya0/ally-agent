// SPDX-License-Identifier: GPL-3.0-only
package documentpreview

import (
	"archive/zip"
	"context"
	"encoding/xml"
	"errors"
	"math"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Limits are independent of worksheet dimensions, ZIP compression and the
// number of times a single shared string is referenced.
const (
	maxSheets       = 16
	maxSheetRows    = 2000
	maxSheetColumns = 128
	maxSheetCells   = 32000 // across the whole HTML page, including blank cells
	maxSheetText    = 8192
)

type workbook struct {
	sheets            []sheetRef
	shared            []string
	styles            []cellStyle
	date1904, clipped bool
}

type sheetRef struct {
	name, part string
	active     bool
}

type cellPosition struct{ row, col int }
type cellRange struct{ first, last cellPosition }
type sheetCell struct {
	text   string
	style  int
	number bool
}
type worksheet struct {
	cells      map[cellPosition]sheetCell
	merges     []cellRange
	widths     [maxSheetColumns + 1]float64
	heights    [maxSheetRows + 1]float64
	rows, cols int
	clipped    bool
}

// LoadSpreadsheetHTML renders OOXML workbooks as an offline, script-free page.
// Only the cached results of formulas are used. Neither macros nor external
// data connections, links, embedded objects or scripts are opened.
func LoadSpreadsheetHTML(ctx context.Context, name string) (string, error) {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".xlsx":
	default:
		return "", errors.New("unsupported spreadsheet")
	}
	var page string
	err := withArchive(ctx, name, func(a *archive) error {
		var book workbook
		if err := book.readSheets(a); err != nil {
			return err
		}
		if err := book.readStyles(a); err != nil {
			return err
		}
		if err := book.readSharedStrings(a); err != nil {
			return err
		}
		var err error
		page, err = book.render(a)
		return err
	})
	return page, err
}

func xlsxInt(s string) int {
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

func xlsxFloat(s string) float64 {
	n, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
		return 0
	}
	return n
}
func xlsxTrue(s string) bool { return s == "1" || s == "true" }

func (b *workbook) readSheets(a *archive) error {
	parts := make(map[string]string)
	err := a.xml("xl/_rels/workbook.xml.rels", func(tok xml.Token) (bool, error) {
		e, ok := tok.(xml.StartElement)
		if !ok || e.Name.Local != "Relationship" || !strings.HasSuffix(attr(e, "Type"), "/worksheet") {
			return false, nil
		}
		if mode := attr(e, "TargetMode"); mode != "" && mode != "Internal" {
			return false, nil
		}
		target := attr(e, "Target")
		part := strings.TrimPrefix(target, "/")
		if !strings.HasPrefix(target, "/") {
			part = "xl/" + target
		}
		id := attr(e, "Id")
		if id != "" && path.Clean(part) == part && strings.HasPrefix(part, "xl/") && a.files[part] != nil {
			parts[id] = part
		}
		return len(parts) >= maxEntries, nil
	})
	if err != nil {
		return err
	}
	index, active := 0, 0
	err = a.xml("xl/workbook.xml", func(tok xml.Token) (bool, error) {
		e, ok := tok.(xml.StartElement)
		if !ok {
			return false, nil
		}
		switch e.Name.Local {
		case "workbookPr":
			b.date1904 = xlsxTrue(attr(e, "date1904"))
		case "workbookView":
			active = xlsxInt(attr(e, "activeTab"))
		case "sheet":
			index++
			if state := attr(e, "state"); state != "" && state != "visible" {
				return false, nil
			}
			part := parts[attr(e, "id")]
			if part == "" {
				b.clipped = true
				return false, nil
			}
			if len(b.sheets) >= maxSheets {
				b.clipped = true
				return true, nil
			}
			name := attr(e, "name")
			if len(name) > 256 {
				return false, ErrLimit
			}
			b.sheets = append(b.sheets, sheetRef{name, part, active == index-1})
		}
		return false, nil
	})
	if err == nil && len(b.sheets) == 0 {
		return errors.New("no visible worksheet")
	}
	return err
}

// Keep complete UTF-8 characters even for a long value in one XML token.
func appendSheetText(dst *strings.Builder, text []byte) bool {
	available := maxSheetText - dst.Len()
	if len(text) <= available {
		dst.Write(text)
		return true
	}
	if available >= 0 {
		for available > 0 && !utf8.RuneStart(text[available]) {
			available--
		}
		dst.Write(text[:available])
		dst.WriteString("…")
	}
	return false
}

func (b *workbook) readSharedStrings(a *archive) error {
	f := a.files["xl/sharedStrings.xml"]
	if f == nil {
		return nil
	}
	var value strings.Builder
	var inText, phonetic bool
	total := 0
	err := a.streamXML(f, func(tok xml.Token) (bool, error) {
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "si":
				value.Reset()
			case "rPh":
				phonetic = true
			case "t":
				inText = !phonetic
			}
		case xml.CharData:
			if inText {
				total += len(t)
				if total > 2<<20 {
					return true, ErrLimit
				}
				if !appendSheetText(&value, t) {
					b.clipped = true
				}
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "rPh":
				phonetic = false
			case "t":
				inText = false
			case "si":
				if len(b.shared) >= 100000 {
					return true, ErrLimit
				}
				b.shared = append(b.shared, value.String())
			}
		}
		return false, nil
	})
	if errors.Is(err, ErrLimit) {
		b.clipped = true
		return nil
	}
	return err
}

// Sheet coordinates are one-based; dimensions declared by Excel can cover the
// entire grid for a single styled cell. Never allocate from those dimensions.
func cellRef(ref string) cellPosition {
	col := 0
	for len(ref) > 0 && ref[0] >= 'A' && ref[0] <= 'Z' {
		col = col*26 + int(ref[0]-'A') + 1
		if col > maxSheetColumns {
			col = maxSheetColumns + 1
		}
		ref = ref[1:]
	}
	return cellPosition{xlsxInt(ref), col}
}

func (b *workbook) readSheet(a *archive, part string, remaining int) (*worksheet, error) {
	s := &worksheet{cells: make(map[cellPosition]sheetCell)}
	var pos cellPosition
	var style int
	var typ, field string
	var cached, formula strings.Builder
	var phonetic, inCell, rootSeen, hasCachedValue bool
	var colRuns int
	err := a.streamXML(a.files[part], func(tok xml.Token) (bool, error) {
		switch t := tok.(type) {
		case xml.StartElement:
			if !rootSeen {
				if t.Name.Local != "worksheet" {
					return false, zip.ErrFormat
				}
				rootSeen = true
			}
			switch t.Name.Local {
			case "col":
				colRuns++
				if colRuns > 2048 {
					return true, ErrLimit
				}
				w := xlsxFloat(attr(t, "width"))
				if xlsxTrue(attr(t, "hidden")) {
					w = -1
				}
				for c := max(1, xlsxInt(attr(t, "min"))); c <= min(maxSheetColumns, xlsxInt(attr(t, "max"))); c++ {
					s.widths[c] = w
				}
			case "row":
				row := xlsxInt(attr(t, "r"))
				if row == 0 {
					row = pos.row + 1
				}
				if row < 1 || row > maxSheetRows || row > remaining {
					return true, ErrLimit
				}
				pos = cellPosition{row, 0}
				s.heights[row] = xlsxFloat(attr(t, "ht"))
				if xlsxTrue(attr(t, "hidden")) {
					s.heights[row] = -1
				}
			case "c":
				if ref := attr(t, "r"); ref != "" {
					pos = cellRef(ref)
				} else {
					pos.col++
				}
				inCell = true
				hasCachedValue = false
				field = ""
				typ, style = attr(t, "t"), xlsxInt(attr(t, "s"))
				cached.Reset()
				formula.Reset()
			case "rPh":
				phonetic = true
			case "v":
				hasCachedValue = inCell
				field = "v"
			case "f", "t":
				field = t.Name.Local
			case "mergeCell":
				left, right, ok := strings.Cut(attr(t, "ref"), ":")
				if !ok {
					break
				}
				p, q := cellRef(left), cellRef(right)
				if p.row < 1 || p.col < 1 || p.row > q.row || p.col > q.col || p.row > maxSheetRows || p.col > maxSheetColumns {
					break
				}
				if len(s.merges) >= 2048 {
					return true, ErrLimit
				}
				if q.row > maxSheetRows || q.col > maxSheetColumns {
					s.clipped = true
				}
				q.row, q.col = min(q.row, maxSheetRows), min(q.col, maxSheetColumns)
				s.rows, s.cols = max(s.rows, q.row), max(s.cols, q.col)
				s.merges = append(s.merges, cellRange{p, q})
			}
		case xml.CharData:
			if inCell && field != "" && !phonetic {
				dest := &cached
				if field == "f" {
					dest = &formula
				}
				if !appendSheetText(dest, t) {
					s.clipped = true
				}
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "v", "f", "t":
				field = ""
			case "rPh":
				phonetic = false
			case "c":
				inCell = false
				if pos.row < 1 || pos.col < 1 || pos.col > maxSheetColumns || pos.row > maxSheetRows {
					s.clipped = true
					break
				}
				value := cached.String()
				number := false
				// A present <v/> is a valid blank result for a string formula.
				// An absent cache or an empty numeric cache still needs the formula fallback.
				if value == "" && formula.Len() != 0 && !(typ == "str" && hasCachedValue) {
					value = "=" + formula.String()
				} else if value != "" {
					switch typ {
					case "s":
						i, err := strconv.Atoi(value)
						if err == nil && i >= 0 && i < len(b.shared) {
							value = b.shared[i]
						} else {
							value = "…"
							s.clipped = true
						}
					case "b":
						if xlsxTrue(value) {
							value = "TRUE"
						} else {
							value = "FALSE"
						}
					case "n", "":
						number = true
					}
				}
				if style >= len(b.styles) {
					style = 0
				}
				s.cells[pos] = sheetCell{value, style, number}
				s.rows, s.cols = max(s.rows, pos.row), max(s.cols, pos.col)
				if len(s.cells) > remaining {
					return true, ErrLimit
				}
			}
		}
		return false, nil
	})
	if errors.Is(err, ErrLimit) && len(s.cells) > 0 {
		s.clipped = true
		err = nil
	}
	if err == nil && !rootSeen {
		return nil, zip.ErrFormat
	}
	return s, err
}
