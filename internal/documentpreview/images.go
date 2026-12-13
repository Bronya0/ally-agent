package documentpreview

import (
	"bytes"
	"encoding/xml"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"math"
	"path"
	"strings"

	"golang.org/x/image/draw"
)

// Resolve only referenced, internal package media. Broken or oversized images
// do not prevent reading text. Decode serially inside the archive load slot.
func (a *archive) loadImages(doc *Document) {
	var refs []*Paragraph
	collect := func(p *Paragraph) {
		if p.Image != "" {
			refs = append(refs, p)
		}
	}
	for i := range doc.Paragraphs {
		p := &doc.Paragraphs[i]
		collect(p)
		for _, cell := range p.Cells {
			for j := range cell {
				collect(&cell[j])
			}
		}
	}
	if len(refs) == 0 {
		return
	}
	targets := map[string]string{}
	err := a.xml("word/_rels/document.xml.rels", func(tok xml.Token) (bool, error) {
		e, ok := tok.(xml.StartElement)
		if !ok || e.Name.Local != "Relationship" || !strings.HasSuffix(attr(e, "Type"), "/image") {
			return false, nil
		}
		if mode := attr(e, "TargetMode"); mode != "" && mode != "Internal" {
			return false, nil
		}
		name := strings.TrimPrefix(attr(e, "Target"), "/word/")
		if strings.HasPrefix(name, "media/") && path.Clean(name) == name {
			targets[attr(e, "Id")] = "word/" + name
		}
		return len(targets) >= maxEntries, nil
	})
	if err != nil {
		doc.Truncated = true
		return
	}
	doc.Images = map[string]image.Image{}
	pixels := 2 << 20 // at most 8 MiB of retained RGBA thumbnails per document
	for _, p := range refs {
		name := targets[p.Image]
		p.Image = name
		if _, ok := doc.Images[name]; ok {
			continue
		}
		if name == "" || len(doc.Images) >= 24 || pixels < 128*128 || a.ctx.Err() != nil {
			doc.Truncated = true
			continue
		}
		side := min(768, int(math.Sqrt(float64(pixels))))
		img := a.thumbnail(name, side)
		doc.Images[name] = img
		if img == nil {
			doc.Truncated = true
			continue
		}
		pixels -= img.Bounds().Dx() * img.Bounds().Dy()
	}
}

func (a *archive) thumbnail(name string, side int) image.Image {
	f := a.files[name]
	const limit = 4 << 20
	if f == nil || f.UncompressedSize64 > limit || int64(f.UncompressedSize64) > a.remaining {
		return nil
	}
	r, err := f.Open()
	if err != nil {
		return nil
	}
	defer r.Close()
	data, err := io.ReadAll(budgetReader{a, io.LimitReader(r, limit+1)})
	if err != nil || len(data) > limit {
		return nil
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || (format != "jpeg" && format != "png" && format != "gif") || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > (6<<20)/cfg.Height || a.ctx.Err() != nil {
		return nil
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil || a.ctx.Err() != nil {
		return nil
	}
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	if longest := max(w, h); longest > side {
		w, h = max(1, w*side/longest), max(1, h*side/longest)
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.ApproxBiLinear.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Src, nil)
	return dst
}
