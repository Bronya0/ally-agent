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
	ui.Column(c.Key("mermaid-fullscreen")).Grow(1).FillWidth().MinHeight(0).Padding(padPage).Gap(gapField).Background(c.Theme().Surface).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
			ui.Text(c, "mermaid").TextColor(a.secondaryInk())
			ui.Spacer(c)
			flat(c, locales.Text("还原")).OnClick(func() { a.mermaidFullscreen = nil })
		})
		a.previewViewSized(c, p.request, true)
	})
}

func mermaidDocument(source string, dark bool) string {
	bg, ink := "#ffffff", "#263653"
	variables := `{darkMode:false,background:"#ffffff",primaryColor:"#dce7fb",primaryTextColor:"#253d80",primaryBorderColor:"#6478ce",secondaryColor:"#fff4c5",secondaryTextColor:"#80501c",tertiaryColor:"#e1f5e9",tertiaryTextColor:"#17673c",lineColor:"#9299a5",textColor:"#263653",edgeLabelBackground:"#ffffff",clusterBkg:"#f6f8fc",clusterBorder:"#cbd5e4",fontFamily:"Microsoft YaHei, sans-serif"}`
	palette := `#ally-diagram .node.ally-pastel-1 > :is(rect,polygon,path,circle,ellipse){fill:#fff4c5;stroke:#d7aa53}#ally-diagram .node.ally-pastel-1 .label{color:#80501c;fill:#80501c}#ally-diagram .node.ally-pastel-2 > :is(rect,polygon,path,circle,ellipse){fill:#e1f5e9;stroke:#54a77a}#ally-diagram .node.ally-pastel-2 .label{color:#17673c;fill:#17673c}#ally-diagram .node.ally-pastel-3 > :is(rect,polygon,path,circle,ellipse){fill:#fbe3e2;stroke:#d67c78}#ally-diagram .node.ally-pastel-3 .label{color:#943f3a;fill:#943f3a}`
	if dark {
		bg, ink = "#1b1b1b", "#dedbe4"
		variables = `{darkMode:true,background:"#1b1b1b",primaryColor:"#494353",primaryTextColor:"#f1eaf4",primaryBorderColor:"#a998b5",secondaryColor:"#3e5552",secondaryTextColor:"#e7f1ed",tertiaryColor:"#5a4847",tertiaryTextColor:"#f3e9e5",lineColor:"#b5aaba",textColor:"#dedbe4",edgeLabelBackground:"#252227",clusterBkg:"#29262d",clusterBorder:"#746b7b",fontFamily:"Microsoft YaHei, sans-serif"}`
		palette = `#ally-diagram .node.ally-pastel-1 > :is(rect,polygon,path,circle,ellipse){fill:#3e5552;stroke:#88aaa1}#ally-diagram .node.ally-pastel-2 > :is(rect,polygon,path,circle,ellipse){fill:#5a4847;stroke:#b6958d}`
	}
	palette += `#ally-diagram .node,#ally-diagram .node *{filter:none !important;box-shadow:none !important;text-shadow:none !important}`
	encoded, _ := json.Marshal(source)
	paletteJSON, _ := json.Marshal(palette)
	errorText, _ := json.Marshal(locales.Text("图表渲染失败，请检查 Mermaid 语法：\n"))
	return `<html><head><meta charset="utf-8"><meta http-equiv="Content-Security-Policy" content="default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data:; font-src data:; connect-src 'none'; base-uri 'none'; form-action 'none'"><style>html{color-scheme:` + map[bool]string{true: "dark", false: "light"}[dark] + `}body{margin:16px;background:` + bg + `;color:` + ink + `;font-family:'Microsoft YaHei',sans-serif}#diagram{display:flex;justify-content:center;min-height:120px}svg{max-width:100%;height:auto}pre{white-space:pre-wrap;overflow-wrap:anywhere}</style></head><body><div id="diagram" role="img" aria-label="` + html.EscapeString(locales.Text("Mermaid 图表")) + `"></div><pre id="error" role="alert" hidden></pre><script>` + mermaidScript() + `</script><script>
mermaid.initialize({startOnLoad:false,securityLevel:'strict',theme:'base',themeVariables:` + variables + `,flowchart:{htmlLabels:false},suppressErrorRendering:true,maxTextSize:100000});
(async()=>{try{const result=await mermaid.render('ally-diagram',` + string(encoded) + `);const diagram=document.getElementById('diagram');diagram.innerHTML=result.svg;const svg=diagram.querySelector('svg');if(svg){let index=0;svg.querySelectorAll('.node.default').forEach(n=>{const shape=n.querySelector(':scope > rect, :scope > polygon, :scope > path, :scope > circle, :scope > ellipse');if([...n.classList].every(c=>c==='node'||c==='default')&&shape&&!shape.style.fill&&!shape.style.stroke){n.classList.add('ally-pastel-'+(index%` + map[bool]string{true: "3", false: "4"}[dark] + `));index++;}});const style=document.createElementNS('http://www.w3.org/2000/svg','style');style.textContent=` + string(paletteJSON) + `;svg.appendChild(style);}}catch(error){document.getElementById('diagram').remove();const out=document.getElementById('error');out.hidden=false;out.textContent=` + string(errorText) + `+String(error.message||error);}finally{window.__allyPreviewReady?.();}})();
</script></body></html>`
}

func (a *desktop) mermaidView(c *ui.Context, block *markdown.CodeBlockView, scope string) {
	if block.Open {
		markdown.DefaultCodeBlock(c, block)
		return
	}
	key := fmt.Sprintf("%s:%d", scope, block.Index)
	dark := a.currentPalette().dark
	if selected, ok := a.mermaidThemes[key]; ok {
		dark = selected
	}
	ui.Column(c.Key("mermaid-" + key)).FillWidth().MinWidth(0).Gap(gapInline).Children(func() {
		container := ui.Row(c.Key("toolbar")).FillWidth().Gap(gapInline).AlignItems(ui.Center)
		container.Children(func() {
			ui.Text(c, "mermaid").FontSize(fsSmall).TextColor(a.secondaryInk())
			ui.Spacer(c)
			flat(c, locales.Text("全屏")).OnClick(func() {
				a.mermaidFullscreen = &mermaidFullscreen{request: previewRequest{Key: key, Kind: "mermaid", Source: block.Code(), Dark: dark}, conversation: a.current()}
			})
			flat(c, locales.Text("在浏览器打开")).OnClick(func() {
				code := block.Code()
				a.job(func() error { return a.core.OpenHTMLPreview("", mermaidDocument(code, dark)) })
			})
			entry := a.previews.entries[key]
			ready := false
			if entry != nil && entry.request.Source == block.Code() && entry.request.Dark == dark && entry.surface != nil && !entry.surface.IsDestroyed() {
				ready, _ = entry.surface.Status()
			}
			flat(c, locales.Text("导出 SVG")).Disabled(!ready).OnClick(func() { a.exportMermaidSVG(key) })
			label := "深色"
			if dark {
				label = "浅色"
			}
			flat(c, locales.Text(label)).OnClick(func() {
				if !dark == a.currentPalette().dark {
					delete(a.mermaidThemes, key)
					return
				}
				if a.mermaidThemes == nil {
					a.mermaidThemes = make(map[string]bool)
				}
				if _, exists := a.mermaidThemes[key]; !exists && len(a.mermaidThemes) >= 64 {
					for old := range a.mermaidThemes {
						delete(a.mermaidThemes, old)
						break
					}
				}
				a.mermaidThemes[key] = !dark
			})
			block.CopyButton(c)
		})
		a.previewView(c, previewRequest{Key: key, Kind: "mermaid", Source: block.Code(), Dark: dark})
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
