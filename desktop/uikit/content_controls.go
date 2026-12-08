package uikit

import (
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/chart"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/richtext"
)

// The host owns the persistent editor/document states and any cached options.
// These adapters do not parse or create background work outside the widget.
func Markdown(source string, options *markdown.Options) ui.Element {
	return markdown.View(source, options).Element
}

func MarkdownStream[V ui.StringValue, D ui.BoolValue](source V, done D, options *markdown.Options) ui.Element {
	return markdown.Stream(source, done, options).Element
}

func CodeEditor(state *editor.State) ui.Element     { return editor.View(state) }
func DiffViewer(state *editor.DiffState) ui.Element { return editor.DiffView(state) }
func RichTextEditor(doc *richtext.Document, options ...richtext.EditorOptions) ui.Element {
	return richtext.Editor(doc, options...)
}
func Chart(axes chart.Axes, build func(ui.Element)) ui.Element {
	return chart.Plot(axes, build)
}
