// SPDX-License-Identifier: GPL-3.0-only
package documentpreview

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"html"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"path"
	"regexp"
	"strings"
	"sync"

	"ally-dev/locales"
	"ally-dev/resources"
)

//go:embed word.html
var wordPage string

var wordScripts = sync.OnceValues(func() (string, error) {
	var scripts strings.Builder
	for _, file := range []string{"preview/jszip.min.js", "preview/docx-preview.min.js"} {
		data, err := resources.Assets.ReadFile(file)
		if err != nil {
			return "", err
		}
		// The optional devtools source map is not part of the offline bundle.
		data, _, _ = bytes.Cut(data, []byte("\n//# sourceMappingURL="))
		scripts.Write(data)
		scripts.WriteString("\n;\n")
	}
	return scripts.String(), nil
})

// LoadWordHTML builds a self-contained, offline page. Never hand the original
// archive to the WebView: a browser ZIP library has no shared expansion budget.
func LoadWordHTML(ctx context.Context, name string) (string, error) {
	if !Supported(name) {
		return "", errors.New("unsupported document")
	}
	var page string
	err := withArchive(ctx, name, func(a *archive) error {
		var buf bytes.Buffer
		p := wordPackage{archive: a, out: zip.NewWriter(&buf), parts: map[string]bool{}}
		err := p.write("_rels/.rels", []byte(`<Relationships><Relationship Id="doc" Type="`+wordRelBase+`officeDocument" Target="word/document.xml"/></Relationships>`))
		if err == nil {
			err = p.add("word/document.xml")
		}
		closeErr := p.out.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		scripts, err := wordScripts()
		if err != nil {
			return err
		}
		layout := strings.NewReplacer(
			"{{nonce}}", rand.Text(),
			"{{libraries}}", scripts,
			"{{loading}}", html.EscapeString(locales.Text("正在加载预览…")),
			"{{failed}}", html.EscapeString(locales.Text("无法预览此文件")),
			"{{open-in-system}}", html.EscapeString(locales.Text("可用“系统打开”查看完整文档。")),
		).Replace(wordPage)
		before, after, ok := strings.Cut(layout, "{{archive}}")
		n := len(before) + len(after) + base64.StdEncoding.EncodedLen(buf.Len())
		if !ok || n > 12<<20 {
			return ErrLimit
		}
		var b strings.Builder
		b.Grow(n)
		b.WriteString(before)
		encoder := base64.NewEncoder(base64.StdEncoding, &b)
		_, _ = encoder.Write(buf.Bytes())
		_ = encoder.Close()
		b.WriteString(after)
		page = b.String()
		return ctx.Err()
	})
	if err != nil {
		return "", err
	}
	return page, nil
}

const wordRelBase = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/"

// Only follow internal, explicitly typed relationships. The fixed graph is
// document -> layout parts -> raster images; no fonts, templates, HTML chunks,
// embedded programs, hyperlinks, SVG or unrelated ZIP entries reach the page.
var wordLayoutPart = regexp.MustCompile(`^(styles|numbering|settings|footnotes|endnotes|header[0-9]*|footer[0-9]*|theme/theme[0-9]*)\.xml$`)
var wordRasterPart = regexp.MustCompile(`^media/(?i:[a-z0-9_.-]+\.(png|jpe?g))$`)

type wordPackage struct {
	*archive
	out                                 *zip.Writer
	parts                               map[string]bool
	nodes, paragraphs, pictures, pixels int
	pageBreaks, repeatingNodes          int
}

func (p *wordPackage) write(name string, data []byte) error {
	w, err := p.out.Create(name)
	if err != nil {
		return err
	}
	_, err = w.Write(data)
	return err
}

func (p *wordPackage) read(name string) ([]byte, error) {
	f := p.files[name]
	if f == nil {
		return nil, zip.ErrFormat
	}
	if f.UncompressedSize64 > maxXMLBytes || int64(f.UncompressedSize64) > p.remaining {
		return nil, ErrLimit
	}
	r, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	data, err := io.ReadAll(budgetReader{p.archive, io.LimitReader(r, maxXMLBytes+1)})
	if len(data) > maxXMLBytes {
		return nil, ErrLimit
	}
	return data, err
}

func (p *wordPackage) add(name string) error {
	if p.parts[name] {
		return nil
	}
	if len(p.parts) >= 96 {
		return ErrLimit
	}
	p.parts[name] = true
	data, err := p.read(name)
	if err != nil {
		return err
	}
	if strings.HasPrefix(name, "word/media/") {
		cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil || format != "jpeg" && format != "png" {
			return zip.ErrFormat
		}
		if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > (6<<20)/cfg.Height {
			return ErrLimit
		}
		p.pixels += cfg.Width * cfg.Height
		if p.pixels > 12<<20 {
			return ErrLimit
		}
		return p.write(name, data)
	}
	if err := p.checkXML(name, data); err != nil {
		return err
	}
	if err := p.write(name, data); err != nil {
		return err
	}
	rels := path.Join(path.Dir(name), "_rels", path.Base(name)+".rels")
	var out bytes.Buffer
	out.WriteString("<Relationships>")
	if p.files[rels] != nil {
		enc := xml.NewEncoder(&out)
		err := p.xml(rels, func(token xml.Token) (bool, error) {
			el, ok := token.(xml.StartElement)
			if !ok || el.Name.Local != "Relationship" {
				return false, nil
			}
			if mode := attr(el, "TargetMode"); mode != "" && mode != "Internal" {
				return false, nil
			}
			target := strings.TrimPrefix(attr(el, "Target"), "/word/")
			kind := path.Base(attr(el, "Type"))
			id := attr(el, "Id")
			if id == "" || len(id) > 128 || p.files["word/"+target] == nil {
				return false, nil
			}
			switch {
			case kind == "image" && wordRasterPart.MatchString(target):
			case name == "word/document.xml" && wordLayoutPart.MatchString(target) && kind == strings.TrimRight(strings.TrimSuffix(path.Base(target), ".xml"), "0123456789"):
			default:
				return false, nil
			}
			if err := p.add("word/" + target); err != nil {
				return false, err
			}
			type Relationship struct {
				Id     string `xml:"Id,attr"`
				Type   string `xml:"Type,attr"`
				Target string `xml:"Target,attr"`
			}
			if out.Len() > 128<<10 {
				return false, ErrLimit
			}
			return false, enc.Encode(Relationship{id, wordRelBase + kind, target})
		})
		if err != nil {
			return err
		}
	}
	out.WriteString("</Relationships>")
	return p.write(rels, out.Bytes())
}

// Bound DOM work too: a small deflated XML part can describe a very large
// tree. Validate without re-encoding, preserving the OOXML namespace prefixes.
func (p *wordPackage) checkXML(name string, data []byte) error {
	d := xml.NewDecoder(bytes.NewReader(data))
	depth, roots := 0, 0
	body := name != "word/document.xml"
	repeating := strings.HasPrefix(name, "word/header") || strings.HasPrefix(name, "word/footer")
	for {
		if err := p.ctx.Err(); err != nil {
			return err
		}
		t, err := d.Token()
		if err == io.EOF {
			if roots != 1 || !body {
				return zip.ErrFormat
			}
			return nil
		}
		if err != nil {
			return err
		}
		switch e := t.(type) {
		case xml.Directive:
			return zip.ErrFormat
		case xml.StartElement:
			depth++
			if depth == 1 {
				roots++
			}
			p.nodes++
			if repeating {
				// Headers and footers are copied onto each rendered page.
				p.repeatingNodes++
			}
			switch e.Name.Local {
			case "body":
				body = body || depth == 2
			case "p":
				p.paragraphs++
			case "blip", "imagedata":
				p.pictures++
			case "lastRenderedPageBreak", "pageBreakBefore", "sectPr":
				p.pageBreaks++
			case "br":
				if attr(e, "type") == "page" {
					p.pageBreaks++
				}
			}
			if depth > 128 || p.nodes > 80000 || p.paragraphs > maxParagraphs ||
				p.pictures > 128 || p.pageBreaks > 256 || p.repeatingNodes*p.pageBreaks > 80000 {
				return ErrLimit
			}
		case xml.EndElement:
			depth--
		}
	}
}
