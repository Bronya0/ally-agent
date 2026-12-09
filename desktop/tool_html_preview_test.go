// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"ally-dev/resources"
	"encoding/base64"
	"strings"
	"testing"
)

func TestToolHTMLDocumentKeepsEmbeddedAssetsAndCallerHTML(t *testing.T) {
	font, err := resources.Assets.ReadFile("fonts/Inter-400.ttf")
	if err != nil {
		t.Fatal(err)
	}
	document := toolHTMLDocument("<p>chart</p>")
	if again := toolHTMLDocument("<p>chart</p>"); again != document {
		t.Fatal("two documents for the same HTML differ")
	}
	if !strings.HasSuffix(document, "<p>chart</p>") {
		t.Fatal("caller HTML is not the tail of the document")
	}
	if !strings.Contains(document, base64.StdEncoding.EncodeToString(font)) {
		t.Fatal("the embedded font is missing from the document")
	}
	// The bundle's own closing tags are escaped, so the only real </script> is
	// the one that ends the preview's script element.
	if count := strings.Count(document, "</script>"); count != 1 {
		t.Fatalf("document has %d closing script tags, want 1", count)
	}
}
