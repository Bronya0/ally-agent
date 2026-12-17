// SPDX-License-Identifier: GPL-3.0-only
package documentpreview

import (
	"encoding/xml"
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode"
)

type cellStyle struct {
	css, format string
}

var themeKeys = []string{"lt1", "dk1", "lt2", "dk2", "accent1", "accent2", "accent3", "accent4", "accent5", "accent6", "hlink", "folHlink"}

// Only numeric properties, checked color values and allowlisted styles reach
// CSS. Worksheet XML and number-format strings are never injected into it.
func readTheme(a *archive) ([]string, error) {
	theme := []string{"FFFFFF", "000000", "E7E6E6", "44546A", "4472C4", "ED7D31", "A5A5A5", "FFC000", "5B9BD5", "70AD47", "0563C1", "954F72"}
	if a.files["xl/theme/theme1.xml"] == nil {
		return theme, nil
	}
	index := -1
	err := a.xml("xl/theme/theme1.xml", func(tok xml.Token) (bool, error) {
		switch e := tok.(type) {
		case xml.StartElement:
			if index >= 0 && (e.Name.Local == "srgbClr" || e.Name.Local == "sysClr") {
				value := attr(e, "val")
				if e.Name.Local == "sysClr" {
					value = attr(e, "lastClr")
				}
				theme[index] = value
				index = -1
			}
			for i, key := range themeKeys {
				if e.Name.Local == key {
					index = i
				}
			}
		case xml.EndElement:
			return e.Name.Local == "clrScheme", nil
		}
		return false, nil
	})
	return theme, err
}

func sheetColor(e xml.StartElement, theme []string) string {
	s := attr(e, "rgb")
	if i, err := strconv.Atoi(attr(e, "theme")); err == nil && i >= 0 && i < len(theme) {
		s = theme[i]
	}
	if i, err := strconv.Atoi(attr(e, "indexed")); err == nil && i >= 0 && i < 24 {
		palette := []string{"000000", "FFFFFF", "FF0000", "00FF00", "0000FF", "FFFF00", "FF00FF", "00FFFF", "800000", "008000", "000080", "808000", "800080", "008080", "C0C0C0", "808080"}
		if i >= 8 {
			i -= 8
		}
		s = palette[i]
	}
	if len(s) == 8 {
		s = s[2:]
	}
	if len(s) != 6 {
		return ""
	}
	value, err := strconv.ParseUint(s, 16, 24)
	if err != nil {
		return ""
	}
	if tint := xlsxFloat(attr(e, "tint")); tint != 0 && tint >= -1 && tint <= 1 {
		var out uint64
		for i := 0; i < 24; i += 8 {
			channel := float64((value >> i) & 255)
			channel = channel*(1-math.Abs(tint)) + 255*max(0, tint)
			out |= uint64(math.Round(channel)) << i
		}
		value = out
	}
	return fmt.Sprintf("#%06x", value)
}

func fontCSS(t xml.StartElement, theme []string) string {
	value := attr(t, "val")
	if value == "0" || value == "false" || value == "none" {
		return ""
	}
	switch t.Name.Local {
	case "b":
		return "font-weight:bold;"
	case "i":
		return "font-style:italic;"
	case "u":
		return "text-decoration:underline;"
	case "strike":
		return "text-decoration:line-through;"
	case "sz":
		if size := xlsxFloat(value); size > 0 {
			return fmt.Sprintf("font-size:%gpt;", max(5, min(size, 72)))
		}
	case "color":
		if color := sheetColor(t, theme); color != "" {
			return "color:" + color + ";"
		}
	case "name":
		if len(value) > 100 || value == "" {
			return ""
		}
		for _, r := range value {
			if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != ' ' && r != '-' && r != '_' {
				return ""
			}
		}
		return "font-family:'" + value + "',Calibri,Arial,sans-serif;"
	}
	return ""
}

func alignmentCSS(t xml.StartElement) string {
	var result string
	switch side := attr(t, "horizontal"); side {
	case "left", "right", "center", "justify":
		result += "text-align:" + side + ";"
	}
	switch side := attr(t, "vertical"); side {
	case "top", "bottom":
		result += "vertical-align:" + side + ";"
	case "center":
		result += "vertical-align:middle;"
	}
	if xlsxTrue(attr(t, "wrapText")) {
		result += "white-space:pre-wrap;overflow-wrap:anywhere;"
	}
	return result
}

func (b *workbook) readStyles(a *archive) error {
	if a.files["xl/styles.xml"] == nil {
		return nil
	}
	theme, err := readTheme(a)
	if err != nil {
		return err
	}
	formats := map[int]string{}
	var fonts, fills, borders []string
	var inCellXfs bool
	var part, side string
	var props strings.Builder
	var xf cellStyle
	pick := func(items []string, e xml.StartElement, name string) string {
		if i := xlsxInt(attr(e, name)); i < len(items) {
			return items[i]
		}
		return ""
	}
	total := 0
	return a.xml("xl/styles.xml", func(tok xml.Token) (bool, error) {
		switch t := tok.(type) {
		case xml.StartElement:
			switch tag := t.Name.Local; tag {
			case "numFmt":
				if code := attr(t, "formatCode"); len(code) <= 256 {
					formats[xlsxInt(attr(t, "numFmtId"))] = code
				}
			case "font", "fill", "border":
				part = tag
				side = ""
				props.Reset()
			case "cellXfs":
				inCellXfs = true
			case "xf":
				if !inCellXfs {
					break
				}
				id := xlsxInt(attr(t, "numFmtId"))
				code, ok := formats[id]
				if !ok {
					code = sheetBuiltinFormat[id]
				}
				xf = cellStyle{css: pick(fonts, t, "fontId") + pick(fills, t, "fillId") + pick(borders, t, "borderId"), format: code}
			case "alignment":
				if inCellXfs {
					xf.css += alignmentCSS(t)
				}
			case "fgColor":
				if color := sheetColor(t, theme); part == "fill" && color != "" {
					props.WriteString("background-color:" + color + ";")
				}
			case "top", "bottom", "left", "right":
				side = ""
				if kind := attr(t, "style"); part == "border" && kind != "" && kind != "none" {
					side = tag
					stroke := "1px solid"
					switch kind {
					case "medium", "thick":
						stroke = "2px solid"
					case "double":
						stroke = "3px double"
					case "dotted":
						stroke = "1px dotted"
					case "dashed", "dashDot", "dashDotDot":
						stroke = "1px dashed"
					}
					props.WriteString("border-" + side + ":" + stroke + " #000;")
				}
			default:
				if part == "font" {
					props.WriteString(fontCSS(t, theme))
				}
				if part == "border" && tag == "color" && side != "" {
					if color := sheetColor(t, theme); color != "" {
						props.WriteString("border-" + side + "-color:" + color + ";")
					}
				}
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "cellXfs":
				inCellXfs = false
			case "font":
				fonts = append(fonts, props.String())
				part = ""
			case "fill":
				fills = append(fills, props.String())
				part = ""
			case "border":
				borders = append(borders, props.String())
				part = ""
			case "xf":
				if inCellXfs {
					b.styles = append(b.styles, xf)
					total += len(xf.css)
				}
			}
		}
		if props.Len() > 2048 || len(xf.css) > 8192 || total > 256<<10 || len(fonts)+len(fills)+len(borders)+len(b.styles)+len(formats) > 8192 {
			return false, ErrLimit
		}
		return false, nil
	})
}
