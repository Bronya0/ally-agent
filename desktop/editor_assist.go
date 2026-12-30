// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"ally-dev/locales"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/ui/editor"
)

const (
	maxAssistIndexBytes = 2 << 20
	maxGoParseBytes     = 512 << 10
	maxAssistWords      = 600
	maxAssistWordBytes  = 96
)

type editorAssistIndex struct {
	version uint64
	words   []editor.Completion
	symbols map[string]editorAssistSymbol
	goFile  bool
}

type editorAssistSymbol struct {
	name, signature, documentation string
	position                       editor.Pos
	kind                           editor.CompletionKind
}

func buildEditorAssistIndex(path, source string, version uint64) *editorAssistIndex {
	idx := &editorAssistIndex{version: version, goFile: strings.EqualFold(filepath.Ext(path), ".go")}
	if len(source) <= maxAssistIndexBytes {
		idx.words = collectAssistWords(path, source)
	} else if idx.goFile {
		idx.words = collectAssistWords(path, "")
	}
	if !idx.goFile || len(source) > maxGoParseBytes {
		return idx
	}

	fset := token.NewFileSet()
	file, _ := parser.ParseFile(fset, path, source, parser.ParseComments|parser.AllErrors)
	if file == nil {
		return idx
	}
	idx.symbols = make(map[string]editorAssistSymbol)
	add := func(name string, pos token.Pos, kind editor.CompletionKind, signature, docs string) {
		if name == "" || len(idx.symbols) >= 1200 {
			return
		}
		p := fset.Position(pos)
		if p.Line <= 0 {
			return
		}
		name = strings.Clone(name)
		idx.symbols[name] = editorAssistSymbol{
			name: name, position: editor.Pos{Line: p.Line - 1, Col: p.Column - 1}, kind: kind,
			signature: compactAssistText(signature, 220), documentation: compactAssistText(docs, 900),
		}
	}
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			sigEnd := fset.Position(d.Name.End()).Offset
			if d.Body != nil {
				sigEnd = fset.Position(d.Body.Pos()).Offset
			}
			start := fset.Position(d.Pos()).Offset
			signature := sourceRange(source, start, sigEnd)
			docs := ""
			if d.Doc != nil {
				docs = d.Doc.Text()
			}
			kind := editor.CompletionFunction
			if d.Recv != nil {
				kind = editor.CompletionMethod
			}
			add(d.Name.Name, d.Name.Pos(), kind, signature, docs)
		case *ast.GenDecl:
			declDocs := ""
			if d.Doc != nil {
				declDocs = d.Doc.Text()
			}
			for _, spec := range d.Specs {
				switch s := spec.(type) {
				case *ast.TypeSpec:
					docs := declDocs
					if s.Doc != nil {
						docs = s.Doc.Text()
					}
					signature := "type " + sourceRange(source, fset.Position(s.Name.Pos()).Offset, fset.Position(s.End()).Offset)
					add(s.Name.Name, s.Name.Pos(), editor.CompletionType, signature, docs)
				case *ast.ValueSpec:
					docs := declDocs
					if s.Doc != nil {
						docs = s.Doc.Text()
					}
					kind := editor.CompletionVariable
					if d.Tok == token.CONST {
						kind = editor.CompletionConstant
					}
					for _, name := range s.Names {
						add(name.Name, name.Pos(), kind, sourceRange(source, fset.Position(s.Pos()).Offset, fset.Position(s.End()).Offset), docs)
					}
				}
			}
		}
	}
	return idx
}

func sourceRange(source string, start, end int) string {
	start = max(0, min(start, len(source)))
	end = max(start, min(end, len(source)))
	return strings.TrimSpace(source[start:end])
}

func compactAssistText(s string, limit int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > limit {
		s = s[:limit]
		for !utf8.ValidString(s) {
			s = s[:len(s)-1]
		}
		s += "…"
	}
	return strings.Clone(s)
}

func collectAssistWords(path, source string) []editor.Completion {
	words := make(map[string]editor.Completion, 128)
	add := func(name string, kind editor.CompletionKind) {
		if len(name) < 2 || len(name) > maxAssistWordBytes || len(words) >= maxAssistWords {
			return
		}
		if _, exists := words[name]; !exists {
			name = strings.Clone(name)
			words[name] = editor.Completion{Label: name, Kind: kind}
		}
	}
	if strings.EqualFold(filepath.Ext(path), ".go") {
		for _, kw := range []string{"append", "break", "case", "chan", "clear", "const", "continue", "default", "defer", "else", "fallthrough", "for", "func", "go", "goto", "if", "import", "interface", "map", "package", "range", "return", "select", "struct", "switch", "type", "var", "bool", "byte", "complex64", "complex128", "error", "float32", "float64", "int", "int8", "int16", "int32", "int64", "rune", "string", "uint", "uint8", "uint16", "uint32", "uint64", "uintptr", "any", "comparable", "close", "copy", "delete", "imag", "len", "make", "max", "min", "new", "panic", "print", "println", "real", "recover"} {
			kind := editor.CompletionKeyword
			if strings.Contains(" bool byte complex64 complex128 error float32 float64 int int8 int16 int32 int64 rune string uint uint8 uint16 uint32 uint64 uintptr any comparable ", " "+kw+" ") {
				kind = editor.CompletionType
			} else if strings.Contains(" append clear close copy delete imag len make max min new panic print println real recover ", " "+kw+" ") {
				kind = editor.CompletionFunction
			}
			add(kw, kind)
		}
	}

	lang := editor.LanguageFor(path)
	if lang != nil && lang.Tokenizer != nil {
		state := uint64(0)
		var tokens []editor.Token
		for line := range strings.SplitSeq(source, "\n") {
			if len(words) >= maxAssistWords {
				break
			}
			tokens, state = lang.Tokenizer.Tokenize(line, state, tokens[:0])
			start := 0
			for _, tok := range tokens {
				end := max(start, min(tok.End, len(line)))
				kind, ok := completionKindForToken(tok.Kind)
				if ok {
					add(line[start:end], kind)
				}
				start = end
			}
		}
	} else {
		addAssistIdentifiers(words, source, maxAssistWords)
	}

	// Sort only the final merged list presented to the editor.
	out := make([]editor.Completion, 0, len(words))
	for _, item := range words {
		out = append(out, item)
	}
	return out
}

func completionKindForToken(kind editor.TokenKind) (editor.CompletionKind, bool) {
	switch kind {
	case editor.TokenKeyword:
		return editor.CompletionKeyword, true
	case editor.TokenType, editor.TokenTag:
		return editor.CompletionType, true
	case editor.TokenFunction:
		return editor.CompletionFunction, true
	case editor.TokenProperty, editor.TokenAttribute:
		return editor.CompletionField, true
	case editor.TokenConstant:
		return editor.CompletionConstant, true
	case editor.TokenVariable:
		return editor.CompletionVariable, true
	default:
		return editor.CompletionText, false
	}
}

func isAssistIdentStart(r rune) bool    { return r == '_' || unicode.IsLetter(r) }
func isAssistIdentContinue(r rune) bool { return isAssistIdentStart(r) || unicode.IsDigit(r) }

func assistWordAt(snapshot editor.Snapshot, offset int) (string, int, int) {
	if snapshot.Len() == 0 {
		return "", 0, 0
	}
	offset = max(0, min(offset, snapshot.Len()-1))
	start, end := offset, offset
	for start > 0 {
		from := max(0, start-utf8.UTFMax)
		r, size := utf8.DecodeLastRuneInString(snapshot.Slice(from, start))
		if r == utf8.RuneError || !isAssistIdentContinue(r) {
			break
		}
		start -= size
	}
	for end < snapshot.Len() {
		r, size := utf8.DecodeRuneInString(snapshot.Slice(end, min(snapshot.Len(), end+utf8.UTFMax)))
		if r == utf8.RuneError || !isAssistIdentContinue(r) {
			break
		}
		end += size
	}
	if start == end || !isAssistIdentStart(firstRune(snapshot.Slice(start, end))) {
		return "", start, end
	}
	return snapshot.Slice(start, end), start, end
}

func firstRune(s string) rune {
	r, _ := utf8.DecodeRuneInString(s)
	return r
}

func (a *desktop) configureEditorAssist(scope editorScope, file *workspaceFile) {
	if file == nil || file.Editor == nil || file.Editor.Buffer == nil {
		return
	}
	st := file.Editor
	st.OnCompletion = func(req editor.CompletionRequest) {
		if !a.workspaceFileCurrent(scope, file) {
			return
		}
		snapshot := st.Buffer.Snapshot()
		if snapshot.Version() != req.Version {
			st.ShowCompletions(-1, nil)
			return
		}
		if req.Prefix == "" && !req.Explicit {
			st.ShowCompletions(-1, nil)
			return
		}
		items := make(map[string]editor.Completion, 720)
		if file.Assist != nil {
			for _, item := range file.Assist.words {
				items[item.Label] = item
			}
			for _, symbol := range file.Assist.symbols {
				items[symbol.name] = editor.Completion{
					Label: symbol.name, Detail: symbol.signature, Documentation: symbol.documentation, Kind: symbol.kind,
				}
			}
		}
		// Nearby identifiers fill gaps in the index without overwriting
		// signatures, documentation or keyword kinds.
		line := snapshot.LineOf(req.Offset)
		limit := len(items) + maxAssistWords
		addAssistIdentifiers(items, snapshot.Line(line), limit)
		for d := 1; d <= 80 && (line >= d || line+d < snapshot.LineCount()) && len(items) < limit; d++ {
			if line >= d {
				addAssistIdentifiers(items, snapshot.Line(line-d), limit)
			}
			if line+d < snapshot.LineCount() {
				addAssistIdentifiers(items, snapshot.Line(line+d), limit)
			}
		}
		start := req.Offset - len(req.Prefix)
		// Only consume a suffix already supplied by this candidate. Other
		// choices retain the editor's default insertion at the caret.
		var suffix string
		if req.Prefix != "" {
			tail := snapshot.Slice(req.Offset, min(snapshot.Len(), req.Offset+maxAssistWordBytes+utf8.UTFMax))
			suffix = tail[:assistIdentEnd(tail)]
		}
		replace := editor.Range{Start: start, End: req.Offset + len(suffix)}
		completions := make([]editor.Completion, 0, len(items))
		for _, item := range items {
			if suffix != "" && len(item.Label) >= len(req.Prefix)+len(suffix) && strings.HasSuffix(item.Label, suffix) {
				item.Range = &replace
			}
			completions = append(completions, item)
		}
		sort.Slice(completions, func(i, j int) bool { return completions[i].Label < completions[j].Label })
		st.ShowCompletions(start, completions)
	}
	st.OnHover = func(req editor.HoverRequest) {
		if !a.workspaceFileCurrent(scope, file) {
			return
		}
		snapshot := st.Buffer.Snapshot()
		if snapshot.Version() != req.Version {
			return
		}
		name, start, end := assistWordAt(snapshot, req.Offset)
		if name == "" {
			return
		}
		text := locales.Text("标识符 · ") + filepath.Base(file.Path) + ":" + strconv.Itoa(snapshot.LineOf(start)+1)
		if strings.EqualFold(filepath.Ext(file.Path), ".go") {
			if idx := a.editorAssistForSnapshot(file, snapshot); idx != nil {
				if symbol, ok := idx.symbols[name]; ok {
					text = symbol.signature
					if symbol.documentation != "" {
						text += "\n" + symbol.documentation
					}
				} else if builtin := goBuiltinHover(name); builtin != "" {
					text = builtin
				}
			} else if builtin := goBuiltinHover(name); builtin != "" {
				text = builtin
			}
		}
		st.ShowHover(start, end, text, nil)
	}
	st.OnDefinition = func(offset int) {
		if !a.workspaceFileCurrent(scope, file) || !strings.EqualFold(filepath.Ext(file.Path), ".go") {
			return
		}
		snapshot := st.Buffer.Snapshot()
		name, _, _ := assistWordAt(snapshot, offset)
		if name == "" {
			return
		}
		if idx := a.editorAssistForSnapshot(file, snapshot); idx != nil {
			if symbol, ok := idx.symbols[name]; ok {
				st.GoTo(symbol.position)
			}
		}
	}
}

func assistIdentEnd(text string) int {
	for i, r := range text {
		if !isAssistIdentContinue(r) {
			return i
		}
	}
	return len(text)
}

func addAssistIdentifiers(items map[string]editor.Completion, text string, limit int) {
	for len(text) > 0 && len(items) < limit {
		r, size := utf8.DecodeRuneInString(text)
		if !isAssistIdentStart(r) {
			text = text[size:]
			continue
		}
		end := assistIdentEnd(text)
		name := text[:end]
		text = text[end:]
		if len(name) < 2 || len(name) > maxAssistWordBytes {
			continue
		}
		if _, exists := items[name]; !exists {
			name = strings.Clone(name)
			items[name] = editor.Completion{Label: name, Kind: editor.CompletionVariable}
		}
	}
}

var goBuiltinHoverText = map[string]string{
	"append":  "append(s []T, values ...T) []T\n向切片追加元素，并返回可能扩容后的切片。",
	"cap":     "cap(v) int\n返回数组、切片、通道或指针数组的容量。",
	"clear":   "clear(m) / clear(s)\n清空 map，或将切片元素置为零值。",
	"close":   "close(ch)\n关闭通道；接收方可通过第二个返回值判断通道是否已关闭。",
	"copy":    "copy(dst, src) int\n复制切片元素，返回实际复制的数量。",
	"delete":  "delete(m, key)\n从 map 删除键；键不存在时不做操作。",
	"len":     "len(v) int\n返回字符串、数组、切片、map 或通道的长度。",
	"make":    "make(T, size...) T\n创建并初始化 slice、map 或 channel。",
	"max":     "max(x, y, ...)\n返回有序类型参数中的最大值。",
	"min":     "min(x, y, ...)\n返回有序类型参数中的最小值。",
	"new":     "new(T) *T\n分配一个 T 零值并返回其指针。",
	"panic":   "panic(v)\n开始 panic 流程；当前 goroutine 的 defer 仍会运行。",
	"recover": "recover() any\n在 deferred 函数中捕获当前 goroutine 的 panic。",
}

func goBuiltinHover(name string) string { return locales.Text(goBuiltinHoverText[name]) }

func (a *desktop) editorAssistForSnapshot(file *workspaceFile, snapshot editor.Snapshot) *editorAssistIndex {
	if file.Assist != nil && file.Assist.version == snapshot.Version() {
		return file.Assist
	}
	if snapshot.Len() > maxGoParseBytes {
		return nil
	}
	index := buildEditorAssistIndex(file.Path, snapshot.String(), snapshot.Version())
	file.Assist = index
	return index
}

func (a *desktop) workspaceFileCurrent(scope editorScope, file *workspaceFile) bool {
	if a.closing || file == nil {
		return false
	}
	if docs := a.editorDocumentsByTab[scope.key()]; docs != nil {
		return docs[editorDocumentKey(file.Path)] == file
	}
	return a.workspaceFiles[scope.key()] == file
}

func (a *desktop) installEditorAssist(scope editorScope, file *workspaceFile, buffer *editor.Buffer, index *editorAssistIndex) {
	if index == nil || buffer == nil || !a.workspaceFileCurrent(scope, file) || file.Editor == nil || file.Editor.Buffer != buffer {
		return
	}
	// Completion can use the original index after edits, as it did before;
	// never replace an index already rebuilt from a newer snapshot.
	if file.Assist != nil && file.Assist.version > index.version {
		return
	}
	file.Assist = index
}

// installWorkspaceFile publishes a completed read after its version was checked.
// Refresh replaces the document, not the selection: the user may have moved
// to another tab or pane while the read was running.
func (a *desktop) installWorkspaceFile(scope editorScope, file, expected *workspaceFile, group int, intent *editorOpenIntent) {
	if !a.editorOpenPaneExists(scope, intent) {
		releaseWorkspaceFileValue(file)
		return
	}
	docs := a.editorDocuments(scope)
	docs[editorDocumentKey(file.Path)] = file
	if expected == nil {
		// Only a new open applies the default. Selecting or refreshing an
		// existing file keeps the user's current preview or source choice.
		if intent.previewMarkupByDefault(workspaceFileKindForPath(file.Path)) {
			file.MarkupPreview = true
		}
		a.openLoadedEditorDocument(scope, file.Path, group, intent)
		return
	}

	key := scope.key()
	if a.workspaceFiles[key] == expected {
		// editorDocuments seeds itself from this pointer. Replace it before
		// releasing the previous editor, even if the path did not change.
		a.workspaceFiles[key] = file
	}
	file.MarkupPreview = expected.MarkupPreview
	previewKey := workspaceFilePreviewKeyFor(scope, file)
	if pending := a.workspacePreview.scheduled; pending != nil && pending.key == previewKey {
		a.workspacePreview.cancelScheduled()
	}
	if a.workspacePreview.mountedFor(previewKey) != nil {
		a.workspacePreview.suspendMounted(scope.key(), file.Path)
	}

	state := a.editorState(scope)
	if expected.loadFailed && fileNeedsWebView(file) && a.activeFile() == file {
		a.prepareWorkspacePreviewSelection(scope, file, state.ActiveGroup)
		a.touchUI("active-file")
	}
	releaseWorkspaceFileValue(expected)
	for id, pane := range state.Groups {
		if editorGroupContainsDocument(pane, file.Path) {
			a.touchUI(editorGroupRegion(scope, id))
		}
	}
}

func (a *desktop) releaseWorkspaceDocument(scope editorScope, file *workspaceFile) {
	if file == nil {
		return
	}
	key := scope.key()
	a.cancelEditorFileLoad(scope, file.Path)
	previewKey := key + "\x00" + normalizeExplorerPath(file.Path)
	state := a.editorStates[key]
	previewOwner := state != nil && state.PreviewGroupSet && editorDocumentKey(state.PreviewFile) == editorDocumentKey(file.Path)
	previewReleased := a.workspacePreview.releaseDocument(previewKey, previewOwner)
	mediaOwnerReleased := previewOwner || a.workspaceFiles[key] == file && (state == nil || !state.PreviewGroupSet)
	if workspaceFileKindForPath(file.Path).hasMediaPlayer() && (previewReleased || mediaOwnerReleased) {
		delete(a.mediaPlayback, key)
	}
	if docs := a.editorDocumentsByTab[key]; docs != nil {
		delete(docs, editorDocumentKey(file.Path))
		if len(docs) == 0 {
			delete(a.editorDocumentsByTab, key)
		}
	}
	if a.workspaceFiles[key] == file {
		delete(a.workspaceFiles, key)
		if state := a.editorStates[key]; state != nil {
			for _, groupID := range layoutGroupIDs(state.Layout) {
				if group := state.Groups[groupID]; group != nil {
					if next := a.editorDocument(scope, group.Active); next != nil {
						a.workspaceFiles[key] = next
						break
					}
				}
			}
		}
	}
	if state := a.editorStates[key]; state != nil {
		for _, group := range state.Groups {
			filtered := group.Tabs[:0]
			for _, path := range group.Tabs {
				if editorDocumentKey(path) != editorDocumentKey(file.Path) {
					filtered = append(filtered, path)
				}
			}
			group.Tabs = filtered
			delete(group.markdownFind, editorDocumentKey(file.Path))
			if editorDocumentKey(group.Active) == editorDocumentKey(file.Path) {
				group.Active = ""
				if len(group.Tabs) > 0 {
					group.Active = group.Tabs[0]
				}
			}
		}
		a.reconcileWorkspacePreviewGroup(scope)
	}
	releaseWorkspaceFileValue(file)
}

func (a *desktop) releaseWorkspaceFile(scope editorScope) {
	key := scope.key()
	a.cancelEditorFileLoads(scope)
	a.workspacePreview.releaseWorkspace(key)
	delete(a.mediaPlayback, key)
	for _, file := range a.editorDocuments(scope) {
		releaseWorkspaceFileValue(file)
	}
	delete(a.workspaceFiles, key)
	delete(a.editorDocumentsByTab, key)
	if state := a.editorStates[key]; state != nil {
		for group := range state.Groups {
			a.dropEditorGroupRegion(scope, group)
		}
	}
	delete(a.editorStates, key)
}

func releaseWorkspaceFileValue(file *workspaceFile) {
	if file == nil {
		return
	}
	if st := file.Editor; st != nil {
		st.OnCompletion, st.OnHover, st.OnDefinition = nil, nil, nil
		st.OnGutterClick, st.ContextMenu, st.OnInput = nil, nil, nil
		st.RenderFindBar, st.RenderGoToLine = nil, nil
		st.RenderCompletions, st.RenderHover = nil, nil
		st.GutterMarks, st.LineBackgrounds, st.TextBackgrounds = nil, nil, nil
	}
	file.PreviewPath = ""
	file.PreviewHTML = ""
	file.PreviewError = ""
	file.MarkupPreview = false
	file.MD = nil
	file.mdSourceBuffer = nil
	file.mdSourceVersion = 0
	file.mdSourceText = ""
	file.mdThemeKey = ""
	file.Assist = nil
	file.Editor = nil
}

func (a *desktop) releaseWorkspaceFiles() {
	a.cancelEditorFileLoads(editorScope{})
	a.releaseAllFilePreviews()
	a.closeFileInfo()
	for _, file := range a.allWorkspaceFiles() {
		releaseWorkspaceFileValue(file)
	}
	a.workspaceFiles = nil
	a.editorDocumentsByTab = nil
	a.editorStates = nil
}
