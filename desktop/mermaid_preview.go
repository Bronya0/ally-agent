// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"ally-dev/locales"
	"ally-dev/resources"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

// Decode the embedded script once, only when a visible preview first needs it.
var mermaidScript = sync.OnceValue(func() string {
	data, err := resources.Assets.ReadFile("preview/mermaid.min.js")
	if err != nil {
		panic(err)
	}
	return strings.ReplaceAll(string(data), "</script", `<\/script`)
})

type mermaidFullscreen struct {
	request      previewRequest
	conversation *conversation
}

func (a *desktop) mermaidFullscreenView(c *ui.Context) {
	p := a.mermaidFullscreen
	ui.Column(c.Key("mermaid-fullscreen")).Fill().Padding(padPage).Gap(gapField).Background(c.Theme().Surface).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
			ui.Text(c, "mermaid").TextColor(a.secondaryInk())
			ui.Spacer(c)
			flat(c, locales.Text("还原")).OnClick(func() { a.mermaidFullscreen = nil })
		})
		a.previewViewSized(c, p.request, true)
	})
}

func mermaidDocument(source string, dark bool) string {
	theme, bg, ink := "redux", "#ffffff", "#303642"
	if dark {
		theme, bg, ink = "redux-dark", "#1b1b1b", "#c9c9cc"
	}
	encoded, _ := json.Marshal(source)
	errorText, _ := json.Marshal(locales.Text("图表渲染失败，请检查 Mermaid 语法：\n"))
	return `<html><head><meta charset="utf-8"><meta http-equiv="Content-Security-Policy" content="default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data:; font-src data:; connect-src 'none'; base-uri 'none'; form-action 'none'"><style>html{color-scheme:` + map[bool]string{true: "dark", false: "light"}[dark] + `}body{margin:16px;background:` + bg + `;color:` + ink + `;font-family:'Microsoft YaHei',sans-serif}#diagram{display:flex;justify-content:center;min-height:120px}svg{max-width:100%;height:auto}pre{white-space:pre-wrap;overflow-wrap:anywhere}</style></head><body><div id="diagram" role="img" aria-label="` + html.EscapeString(locales.Text("Mermaid 图表")) + `"></div><pre id="error" role="alert" hidden></pre><script>` + mermaidScript() + `</script><script>
mermaid.initialize({startOnLoad:false,securityLevel:'strict',theme:'` + theme + `',flowchart:{htmlLabels:false},suppressErrorRendering:true,maxTextSize:100000});
(async()=>{try{const result=await mermaid.render('ally-diagram',` + string(encoded) + `);document.getElementById('diagram').innerHTML=result.svg;}catch(error){document.getElementById('diagram').remove();const out=document.getElementById('error');out.hidden=false;out.textContent=` + string(errorText) + `+String(error.message||error);}finally{window.__allyPreviewReady?.();}})();
</script></body></html>`
}

func (a *desktop) mermaidView(c *ui.Context, block *markdown.CodeBlockView, scope string) {
	if block.Open {
		markdown.DefaultCodeBlock(c, block)
		return
	}
	key := fmt.Sprintf("%s:%d", scope, block.Index)
	ui.Column(c.Key("mermaid-" + key)).FillWidth().MinWidth(0).Gap(gapInline).Children(func() {
		container := ui.Row(c.Key("toolbar")).FillWidth().Gap(gapInline).AlignItems(ui.Center)
		source := ui.Local(container, "source", func() bool { return false })
		container.Children(func() {
			ui.Text(c, "mermaid").FontSize(fsSmall).TextColor(a.secondaryInk())
			ui.Spacer(c)
			label := locales.Text("查看源码")
			if *source {
				label = locales.Text("查看图表")
			}
			flat(c, label).OnClick(func() { *source = !*source })
			flat(c, locales.Text("全屏")).OnClick(func() {
				a.mermaidFullscreen = &mermaidFullscreen{request: previewRequest{Key: key, Kind: "mermaid", Source: block.Code(), Dark: a.currentPalette().dark}, conversation: a.current()}
			})
			flat(c, locales.Text("在浏览器打开")).OnClick(func() {
				code, dark := block.Code(), a.currentPalette().dark
				a.job(func() error { return a.core.OpenHTMLPreview("", mermaidDocument(code, dark)) })
			})
			entry := a.previews.entries[key]
			ready := false
			if entry != nil && entry.request.Source == block.Code() && entry.request.Dark == a.currentPalette().dark && entry.surface != nil && !entry.surface.IsDestroyed() {
				ready, _ = entry.surface.Status()
			}
			flat(c, locales.Text("导出 SVG")).Disabled(!ready).OnClick(func() { a.exportMermaidSVG(key) })
			block.CopyButton(c)
		})
		if *source {
			block.Body(c)
			return
		}
		a.previewView(c, previewRequest{Key: key, Kind: "mermaid", Source: block.Code(), Dark: a.currentPalette().dark})
	})
}

func (a *desktop) exportMermaidSVG(key string) {
	entry := a.previews.entries[key]
	if entry == nil || entry.request.Kind != "mermaid" {
		return
	}
	preview, ok := entry.surface.(*nativePreview)
	if !ok || preview.IsDestroyed() {
		return
	}
	page := preview.view.Page()
	a.job(func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		value, err := page.EvalContext(ctx, `(()=>{const svg=document.querySelector('#diagram svg');return svg ? new XMLSerializer().serializeToString(svg) : '';})()`)
		if err != nil {
			return err
		}
		svg, _ := value.(string)
		if !strings.Contains(svg, "<svg") {
			return errors.New(locales.Text("图表尚未渲染完成"))
		}
		path, err := a.core.ExportTextFile("diagram.svg", svg, "SVG", "*.svg")
		if err == nil && path != "" {
			a.win.Update(func() { a.notifySuccess(locales.Text("已导出：") + path) })
		}
		return err
	})
}
