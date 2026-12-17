// Package documentpreview reads bounded, offline Office document previews. It
// never extracts archives to disk, follows links or fetches external media.
package documentpreview

import (
	"archive/zip"
	"context"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
)

const (
	MaxFileBytes  = 32 << 20
	maxXMLBytes   = 4 << 20
	maxTextBytes  = 512 << 10
	maxEntries    = 4096
	maxParagraphs = 2000
)

var ErrLimit = errors.New("document exceeds preview limit")
var slots = make(chan struct{}, 1)

func Supported(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".docx":
		return true
	}
	return false
}

// withArchive processes only one Office archive at a time. Canceled callers
// waiting for the slot retain no archive or preview buffers.
func withArchive(ctx context.Context, name string, visit func(*archive) error) error {
	select {
	case slots <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-slots }()
	if err := ctx.Err(); err != nil {
		return err
	}
	// Opening a FIFO can block before cancellation is possible, stalling all previews.
	info, err := os.Stat(name)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return zip.ErrFormat
	}
	f, err := os.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err = f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return zip.ErrFormat
	}
	if info.Size() > MaxFileBytes {
		return ErrLimit
	}
	if err := checkDirectory(f, info.Size()); err != nil {
		return err
	}
	z, err := zip.NewReader(f, info.Size())
	if err != nil {
		return err
	}
	if len(z.File) > maxEntries {
		return ErrLimit
	}
	a := archive{ctx: ctx, files: make(map[string]*zip.File, len(z.File)), remaining: 12 << 20}
	seen := make(map[string]struct{}, len(z.File))
	for _, entry := range z.File {
		part := strings.TrimSuffix(entry.Name, "/")
		if part == "" || part == "." || part == ".." || strings.HasPrefix(part, "/") ||
			strings.HasPrefix(part, "../") || strings.ContainsAny(part, "\\:\x00") || path.Clean(part) != part {
			return zip.ErrFormat
		}
		key := strings.ToLower(part)
		if _, ok := seen[key]; ok {
			return zip.ErrFormat
		}
		seen[key] = struct{}{}
		a.files[entry.Name] = entry
	}
	return visit(&a)
}

// Bound the central directory BEFORE archive/zip allocates one File per entry.
// ZIP64/multi-volume packages fall back to properties rather than expanding.
func checkDirectory(f *os.File, size int64) error {
	if size < 22 {
		return zip.ErrFormat
	}
	n := min(size, 65557)
	buf := make([]byte, n)
	if _, err := f.ReadAt(buf, size-n); err != nil {
		return err
	}
	for i := len(buf) - 22; i >= 0; i-- {
		if string(buf[i:i+4]) != "PK\x05\x06" {
			continue
		}
		if i+22+int(binary.LittleEndian.Uint16(buf[i+20:])) != len(buf) {
			continue
		}
		entries := binary.LittleEndian.Uint16(buf[i+10:])
		if entries > maxEntries || binary.LittleEndian.Uint16(buf[i+4:]) != 0 || binary.LittleEndian.Uint16(buf[i+6:]) != 0 || binary.LittleEndian.Uint32(buf[i+12:]) > 2<<20 {
			return ErrLimit
		}
		return nil
	}
	return zip.ErrFormat
}

type archive struct {
	ctx       context.Context
	files     map[string]*zip.File
	remaining int64
}
type budgetReader struct {
	a *archive
	r io.Reader
}

func (r budgetReader) Read(p []byte) (int, error) {
	if err := r.a.ctx.Err(); err != nil {
		return 0, err
	}
	if r.a.remaining <= 0 {
		return 0, ErrLimit
	}
	n, err := r.r.Read(p[:min(int64(len(p)), r.a.remaining)])
	r.a.remaining -= int64(n)
	return n, err
}
func (a *archive) xml(name string, visit func(xml.Token) (bool, error)) error {
	f := a.files[name]
	if f == nil {
		return errors.New("document content is missing")
	}
	if f.UncompressedSize64 > maxXMLBytes {
		return ErrLimit
	}
	return a.streamXML(f, visit)
}

// A worksheet can be many MB. A caller that tolerates a partial preview can
// stop at the visible prefix, still subject to both XML and archive budgets.
func (a *archive) streamXML(f *zip.File, visit func(xml.Token) (bool, error)) error {
	if f == nil {
		return zip.ErrFormat
	}
	r, err := f.Open()
	if err != nil {
		return err
	}
	defer r.Close()
	limited := &io.LimitedReader{R: r, N: maxXMLBytes + 1}
	return walkXML(a.ctx, xml.NewDecoder(budgetReader{a, limited}), limited, func(t xml.Token, _ int) (bool, error) {
		return visit(t)
	})
}

// walkXML applies the same cancellation and depth limit to buffered Word
// parts and streamed XML. A stream can also enforce its byte budget.
func walkXML(ctx context.Context, d *xml.Decoder, limited *io.LimitedReader, visit func(xml.Token, int) (bool, error)) error {
	depth := 0
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		t, err := d.Token()
		if limited != nil && limited.N == 0 {
			return ErrLimit
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		switch t.(type) {
		case xml.StartElement:
			depth++
			if depth > 128 {
				return ErrLimit
			}
		case xml.EndElement:
			depth--
		}
		stop, err := visit(t, depth)
		if err != nil {
			return err
		}
		if stop {
			return nil
		}
	}
}
func attr(e xml.StartElement, name string) string {
	for _, a := range e.Attr {
		if a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}
