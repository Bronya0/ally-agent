// SPDX-License-Identifier: GPL-3.0-only
package documentpreview

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"strings"
	"testing"

	xhtml "golang.org/x/net/html"
)

func wordLayoutExample(t *testing.T) string {
	t.Helper()
	pic := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for y := range 8 {
		for x := range 8 {
			pic.Set(x, y, color.RGBA{32, 104, 255, 255})
		}
	}
	var pngData bytes.Buffer
	if err := png.Encode(&pngData, pic); err != nil {
		t.Fatal(err)
	}
	const namespaces = ` xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"`
	return archiveFixture(t, ".DoCx", map[string]string{
		"word/document.xml": `<w:document` + namespaces + ` xmlns:wp="http://schemas.openxmlformats.org/drawingml/2006/wordprocessingDrawing" xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:pic="http://schemas.openxmlformats.org/drawingml/2006/picture">
<w:body>
<w:p><w:pPr><w:pStyle w:val="Heading1"/></w:pPr><w:r><w:t>季度报告</w:t></w:r></w:p>
<w:p><w:hyperlink r:id="url"><w:r><w:t>只读链接 &amp; &lt;/script&gt;</w:t></w:r></w:hyperlink></w:p>
<w:tbl><w:tblPr><w:tblW w:w="5600" w:type="dxa"/></w:tblPr><w:tblGrid><w:gridCol w:w="2800"/><w:gridCol w:w="2800"/></w:tblGrid>
<w:tr><w:tc><w:tcPr><w:gridSpan w:val="2"/><w:shd w:fill="F5DEB3"/></w:tcPr><w:p><w:r><w:t>合并标题</w:t></w:r></w:p></w:tc></w:tr>
<w:tr><w:tc><w:p><w:r><w:t>收入</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>120.00</w:t></w:r></w:p></w:tc></w:tr></w:tbl>
<w:p><w:r><w:drawing><wp:inline><wp:extent cx="400000" cy="400000"/><a:graphic><a:graphicData><pic:pic><pic:blipFill><a:blip r:embed="logo"/></pic:blipFill><pic:spPr><a:xfrm><a:ext cx="400000" cy="400000"/></a:xfrm></pic:spPr></pic:pic></a:graphicData></a:graphic></wp:inline></w:drawing></w:r></w:p>
<w:altChunk r:id="chunk"/>
<w:p><w:r><w:br w:type="page"/></w:r></w:p><w:p><w:r><w:t>第二页</w:t></w:r></w:p>
<w:sectPr><w:headerReference w:type="default" r:id="header"/><w:pgSz w:w="11906" w:h="16838"/><w:pgMar w:top="1440" w:bottom="1440" w:left="1440" w:right="1440" w:header="720" w:footer="720"/></w:sectPr>
</w:body></w:document>`,
		"word/_rels/document.xml.rels": `<Relationships>
<Relationship Id="s" Type="rel/styles" Target="styles.xml"/>
<Relationship Id="logo" Type="rel/image" Target="/word/media/logo.png"/>
<Relationship Id="header" Type="rel/header" Target="header1.xml"/>
<Relationship Id="url" Type="rel/hyperlink" TargetMode="External" Target="https://example.invalid/private"/>
<Relationship Id="ignored" Type="rel/image" TargetMode="External" Target="media/foreign.png"/>
<Relationship Id="svg" Type="rel/image" Target="media/shape.svg"/>
<Relationship Id="chunk" Type="rel/aFChunk" Target="custom.html"/>
</Relationships>`,
		"word/styles.xml":        `<w:styles` + namespaces + `><w:style w:type="paragraph" w:styleId="Heading1"><w:pPr><w:jc w:val="center"/></w:pPr><w:rPr><w:b/><w:color w:val="2345AB"/><w:sz w:val="36"/></w:rPr></w:style></w:styles>`,
		"word/header1.xml":       `<w:hdr` + namespaces + `><w:p><w:r><w:t>页眉</w:t></w:r></w:p></w:hdr>`,
		"word/media/logo.png":    pngData.String(),
		"word/media/foreign.png": "invalid",
		"word/media/shape.svg":   "<svg/>",
		"word/custom.html":       "<script>alert(1)</script>",
		"word/vbaProject.bin":    "do not include",
	})
}

func TestWordHTMLOnlyDeliversBoundedLayoutParts(t *testing.T) {
	name := wordLayoutExample(t)
	page, err := LoadWordHTML(t.Context(), name)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(name, name+".closed"); err != nil {
		t.Fatal(err)
	}
	z := xhtml.NewTokenizer(strings.NewReader(page))
	var data []byte
	var policy, nonce string
	for {
		kind := z.Next()
		if kind == xhtml.ErrorToken {
			break
		}
		if kind != xhtml.StartTagToken {
			continue
		}
		e := z.Token()
		for _, a := range e.Attr {
			if e.Data == "meta" && a.Key == "content" && strings.HasPrefix(a.Val, "default-src") {
				policy = a.Val
			}
			if e.Data != "script" {
				continue
			}
			switch a.Key {
			case "src":
				t.Fatal("must not fetch JavaScript")
			case "nonce":
				nonce = a.Val
			case "id":
				if a.Val == "package" && z.Next() == xhtml.TextToken {
					data, err = base64.StdEncoding.DecodeString(string(z.Text()))
					if err != nil {
						t.Fatal(err)
					}
				}
			}
		}
	}
	if len(nonce) < 16 || !strings.Contains(policy, "script-src 'nonce-"+nonce+"'") || !strings.Contains(policy, "connect-src 'none'") {
		t.Fatal("style-only CSP with nonce-bound renderer required")
	}
	packed, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	contents := map[string]string{}
	for _, f := range packed.File {
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		part, err := io.ReadAll(r)
		r.Close()
		if err != nil {
			t.Fatal(err)
		}
		contents[f.Name] = string(part)
	}
	if !strings.Contains(contents["word/styles.xml"], "2345AB") || !strings.Contains(contents["word/document.xml"], "合并标题") || !strings.Contains(contents["word/header1.xml"], "页眉") || contents["word/media/logo.png"] == "" {
		t.Fatal("missing layout or media")
	}
	for _, name := range []string{"word/custom.html", "word/media/shape.svg", "word/media/foreign.png", "word/vbaProject.bin"} {
		if _, ok := contents[name]; ok {
			t.Errorf("unexpected part: %s", name)
		}
	}
	rels := contents["word/_rels/document.xml.rels"]
	if !strings.Contains(rels, "media/logo.png") || strings.Contains(rels, "External") || strings.Contains(rels, "example.invalid") || strings.Contains(rels, "chunk") {
		t.Fatalf("unexpected relationships: %s", rels)
	}
}

func TestWordHTMLRejectsInvalidOrOversizedDocument(t *testing.T) {
	for _, body := range []string{"<!DOCTYPE document><document><body/></document>", "<document><body><p>", "<document><body>" + strings.Repeat("<p/>", maxParagraphs+1) + "</body></document>"} {
		name := archiveFixture(t, ".docx", map[string]string{"word/document.xml": body})
		if page, err := LoadWordHTML(t.Context(), name); err == nil || page != "" {
			t.Fatal("expected no HTML for invalid or oversized document")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := LoadWordHTML(ctx, "unused.docx"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
