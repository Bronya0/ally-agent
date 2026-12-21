package uikit

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// A copied kit must not depend on an application module, including indirect
// imports through a host helper. Check every source file, even platform files
// that the current target does not compile. The host-specific gallery lives
// in a separate directory and is intentionally not included.
func TestPortableImports(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("cannot enumerate UIKit sources: %v", err)
	}
	for _, name := range files {
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, spec := range file.Imports {
			path, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if path == "github.com/egoist/mygo" || strings.HasPrefix(path, "github.com/egoist/mygo/") || path == "golang.org/x/sys/windows" {
				continue
			}
			if _, err := os.Stat(filepath.Join(runtime.GOROOT(), "src", filepath.FromSlash(path))); err != nil {
				t.Errorf("%s imports %q: UIKit may depend only on the standard library, MyGo and the Windows platform adapter", name, path)
			}
		}
	}
}
