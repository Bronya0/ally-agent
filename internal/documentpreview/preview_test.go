package documentpreview

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func archiveFixture(t *testing.T, ext string, files map[string]string) string {
	t.Helper()
	name := filepath.Join(t.TempDir(), "sample"+ext)
	f, err := os.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	for name, content := range files {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err = z.Close(); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	return name
}

func TestWordPreviewReadsRunsHeadingsAndClosesArchive(t *testing.T) {
	name := archiveFixture(t, ".docx", map[string]string{"word/document.xml": `<w:document xmlns:w="word"><w:body><w:p><w:pPr><w:pStyle w:val="Heading1"/></w:pPr><w:r><w:t>文档标题</w:t></w:r></w:p><w:p><w:r><w:t>hello &amp; </w:t></w:r><w:r><w:t>world</w:t><w:tab/><w:t>内容</w:t><w:br/><w:t>下一行</w:t></w:r></w:p></w:body></w:document>`})
	doc, err := Load(context.Background(), name)
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Paragraphs) != 2 || doc.Paragraphs[0].Heading != 1 || doc.Paragraphs[1].Text != "hello & world\t内容\n下一行" {
		t.Fatalf("unexpected preview: %+v", doc)
	}
	// A decoded preview must not retain the zip/file handle on Windows.
	if err := os.Rename(name, name+".closed"); err != nil {
		t.Fatal(err)
	}
}

func TestDocumentPreviewLimitsAndCancellation(t *testing.T) {
	t.Run("paragraphs", func(t *testing.T) {
		name := archiveFixture(t, ".docx", map[string]string{"word/document.xml": "<document>" + strings.Repeat("<p><r><t>内容</t></r></p>", maxParagraphs+10) + "</document>"})
		doc, err := Load(context.Background(), name)
		if err != nil || !doc.Truncated || len(doc.Paragraphs) != maxParagraphs {
			t.Fatalf("limit: doc=%+v err=%v", doc, err)
		}
	})
	t.Run("expanded XML", func(t *testing.T) {
		name := archiveFixture(t, ".docx", map[string]string{"word/document.xml": strings.Repeat("x", maxXMLBytes+1)})
		if _, err := Load(context.Background(), name); !errors.Is(err, ErrLimit) {
			t.Fatalf("expanded XML limit: %v", err)
		}
	})
	t.Run("XML nesting", func(t *testing.T) {
		name := archiveFixture(t, ".docx", map[string]string{"word/document.xml": strings.Repeat("<p>", 140) + strings.Repeat("</p>", 140)})
		if _, err := Load(context.Background(), name); !errors.Is(err, ErrLimit) {
			t.Fatalf("XML depth limit: %v", err)
		}
	})
	t.Run("central directory", func(t *testing.T) {
		files := map[string]string{}
		for i := 0; i <= maxEntries; i++ {
			files[fmt.Sprint(i)] = ""
		}
		name := archiveFixture(t, ".docx", files)
		if _, err := Load(context.Background(), name); !errors.Is(err, ErrLimit) {
			t.Fatalf("entry limit: %v", err)
		}
	})
	t.Run("canceled queued load", func(t *testing.T) {
		slots <- struct{}{}
		defer func() { <-slots }()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := Load(ctx, "unused.docx"); !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled: %v", err)
		}
	})
}

func TestWordInlineImagesStylesAndTables(t *testing.T) {
	var data bytes.Buffer
	if err := png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 900, 300))); err != nil {
		t.Fatal(err)
	}
	name := archiveFixture(t, ".docx", map[string]string{
		"word/document.xml":            `<document><p><pPr><jc val="center"/></pPr><r><rPr><b/><i/><u val="single"/></rPr><t>before</t><blip embed="picture"/></r><r><rPr><b val="0"/><strike/></rPr><t>after</t></r></p><tbl><tr><tc><p><r><t>cell</t></r></p></tc><tc><p><r><blip embed="again"/></r></p></tc></tr></tbl></document>`,
		"word/_rels/document.xml.rels": `<Relationships><Relationship Id="picture" Type="rel/image" Target="media/photo.png"/><Relationship Id="again" Type="rel/image" Target="/word/media/photo.png"/></Relationships>`,
		"word/media/photo.png":         data.String(),
	})
	doc, err := Load(t.Context(), name)
	if err != nil || doc.Truncated || len(doc.Paragraphs) != 4 {
		t.Fatalf("doc=%+v err=%v", doc, err)
	}
	p := doc.Paragraphs
	if p[0].Align != "center" || p[0].Runs[0] != (Run{Text: "before", Bold: true, Italic: true, Underline: true}) || p[2].Runs[0] != (Run{Text: "after", Strike: true}) {
		t.Fatalf("runs: %+v", p)
	}
	if len(p[3].Cells) != 2 || p[3].Cells[0][0].Text != "cell" || p[3].Cells[1][0].Image != p[1].Image {
		t.Fatalf("row: %+v", p[3])
	}
	img := doc.Images[p[1].Image]
	if len(doc.Images) != 1 || img == nil || img.Bounds().Dx() >= 900 || img.Bounds().Dy()*3 != img.Bounds().Dx() {
		t.Fatal("expected one shared, scaled thumbnail")
	}
}

func TestWordMissingOrExternalImagesKeepText(t *testing.T) {
	name := archiveFixture(t, ".docx", map[string]string{
		"word/document.xml":            `<document><p><r><blip embed="external"/><blip embed="bad"/><t>readable</t></r></p></document>`,
		"word/_rels/document.xml.rels": `<Relationships><Relationship Id="external" Type="rel/image" Target="media/external.png" TargetMode="External"/><Relationship Id="bad" Type="rel/image" Target="media/bad.png"/></Relationships>`,
		"word/media/bad.png":           "bad data",
	})
	doc, err := Load(t.Context(), name)
	if err != nil || !doc.Truncated || doc.Paragraphs[0].Image != "" || doc.Paragraphs[2].Text != "readable" || doc.Images[doc.Paragraphs[1].Image] != nil {
		t.Fatalf("doc=%+v err=%v", doc, err)
	}
}
