package documentpreview

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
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

func TestDocumentPreviewLimitsAndCancellation(t *testing.T) {
	t.Run("expanded XML", func(t *testing.T) {
		name := archiveFixture(t, ".docx", map[string]string{"word/document.xml": strings.Repeat("x", maxXMLBytes+1)})
		if _, err := LoadWordHTML(t.Context(), name); !errors.Is(err, ErrLimit) {
			t.Fatalf("expanded XML limit: %v", err)
		}
	})
	t.Run("XML nesting", func(t *testing.T) {
		name := archiveFixture(t, ".docx", map[string]string{"word/document.xml": strings.Repeat("<p>", 140) + strings.Repeat("</p>", 140)})
		if _, err := LoadWordHTML(t.Context(), name); !errors.Is(err, ErrLimit) {
			t.Fatalf("XML depth limit: %v", err)
		}
	})
	t.Run("central directory", func(t *testing.T) {
		files := map[string]string{}
		for i := 0; i <= maxEntries; i++ {
			files[fmt.Sprint(i)] = ""
		}
		name := archiveFixture(t, ".docx", files)
		if _, err := LoadWordHTML(t.Context(), name); !errors.Is(err, ErrLimit) {
			t.Fatalf("entry limit: %v", err)
		}
	})
	t.Run("canceled queued load", func(t *testing.T) {
		slots <- struct{}{}
		defer func() { <-slots }()
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := LoadWordHTML(ctx, "unused.docx"); !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled: %v", err)
		}
	})
}
