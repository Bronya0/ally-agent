package documentpreview

import (
	"encoding/xml"
	"strconv"
	"strings"
)

type Run struct {
	Text                            string
	Bold, Italic, Underline, Strike bool
}

func wordEnabled(e xml.StartElement) bool {
	switch attr(e, "val") {
	case "0", "false", "off", "none":
		return false
	}
	return true
}

// Keep paragraphs as the virtual list unit. A simple table row occupies one
// item, with its constituent paragraphs grouped by cell. Flatten nested tables.
func (a *archive) word() (*Document, error) {
	doc := &Document{}
	var p, row Paragraph
	var run Run
	var text strings.Builder
	var inText, inRun bool
	var depth, tableDepth, blocks, runs int
	remaining := maxTextBytes
	appendBlock := func(block Paragraph) {
		if n := len(row.Cells); n > 0 {
			row.Cells[n-1] = append(row.Cells[n-1], block)
		} else {
			doc.Paragraphs = append(doc.Paragraphs, block)
		}
		blocks++
	}
	flush := func() {
		if text.Len() > 0 {
			p.Text = text.String()
			if len(p.Runs) == 1 && p.Runs[0] == (Run{Text: p.Text}) {
				p.Runs = nil
			}
			appendBlock(p)
			text.Reset()
			p.Runs = nil
		}
	}
	write := func(s string) {
		if len(s) > remaining {
			doc.Truncated = true
			return
		}
		remaining -= len(s)
		text.WriteString(s)
		part := run
		part.Text = s
		p.Runs = append(p.Runs, part)
		runs++
	}
	err := a.xml("word/document.xml", func(tok xml.Token) (bool, error) {
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "tbl":
				tableDepth++
			case "tc":
				if tableDepth == 1 {
					if len(row.Cells) >= 64 {
						doc.Truncated = true
						return true, nil
					}
					row.Cells = append(row.Cells, nil)
				}
			case "p":
				depth++
				if depth == 1 {
					p = Paragraph{}
					run = Run{}
				}
			case "pStyle":
				style := strings.ToLower(attr(t, "val"))
				if strings.HasPrefix(style, "heading") {
					n, _ := strconv.Atoi(strings.TrimSpace(style[7:]))
					p.Heading = min(6, max(0, n))
				}
				if strings.HasPrefix(style, "listbullet") {
					write("• ")
				}
				if style == "title" {
					p.Heading = 1
				}
			case "jc":
				if depth > 0 {
					p.Align = attr(t, "val")
				}
			case "r":
				run = Run{}
				inRun = true
			case "b", "bCs":
				if inRun {
					run.Bold = wordEnabled(t)
				}
			case "i", "iCs":
				if inRun {
					run.Italic = wordEnabled(t)
				}
			case "u":
				if inRun {
					run.Underline = wordEnabled(t)
				}
			case "strike":
				if inRun {
					run.Strike = wordEnabled(t)
				}
			case "t":
				inText = true
			case "tab":
				if depth > 0 && inRun {
					write("\t")
				}
			case "br", "cr":
				if depth > 0 {
					write("\n")
				}
			case "blip", "imagedata":
				if depth > 0 {
					id := attr(t, "embed")
					if t.Name.Local == "imagedata" {
						id = attr(t, "id")
					}
					if id != "" {
						flush()
						if blocks < maxParagraphs {
							appendBlock(Paragraph{Image: id, Align: p.Align})
						}
					}
				}
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "tbl":
				tableDepth--
			case "tr":
				if tableDepth == 1 && len(row.Cells) > 0 {
					doc.Paragraphs = append(doc.Paragraphs, row)
					row = Paragraph{}
				}
			case "r":
				inRun = false
				run = Run{}
			case "t":
				inText = false
			case "p":
				depth--
				if depth == 0 {
					flush()
				}
			}
		case xml.CharData:
			if inText && depth > 0 {
				write(string(t))
			}
		}
		if remaining <= 0 || runs >= 16384 || blocks >= maxParagraphs || len(doc.Paragraphs) >= maxParagraphs {
			doc.Truncated = true
		}
		return doc.Truncated, nil
	})
	if err != nil {
		return nil, err
	}
	if doc.Truncated {
		flush()
		if len(row.Cells) > 0 {
			doc.Paragraphs = append(doc.Paragraphs, row)
		}
	}
	a.loadImages(doc)
	return doc, a.ctx.Err()
}
