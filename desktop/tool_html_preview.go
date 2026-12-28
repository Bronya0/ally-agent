// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"encoding/base64"
	"strings"
	"sync"

	"ally-dev/locales"
	"ally-dev/resources"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// toolHTMLPrefix is everything toolHTMLDocument puts before the caller's HTML:
// the embedded ECharts bundle plus the embedded font as a data URI. Both come
// from the binary and never change, while every preview load used to read them
// out of the embedded FS again and re-encode the font.
var toolHTMLPrefix struct {
	once  sync.Once
	value string
}

func toolHTMLDocument(html string) string {
	toolHTMLPrefix.once.Do(func() {
		script, _ := resources.Assets.ReadFile("preview/echarts.min.js")
		font, _ := resources.Assets.ReadFile("fonts/Inter-400.ttf")
		toolHTMLPrefix.value = `<meta charset="utf-8"><style>@font-face{font-family:Inter;src:url(data:font/ttf;base64,` + base64.StdEncoding.EncodeToString(font) + `)}html{color-scheme:dark}body{margin:12px;background:#1b1b1b;color:#c9c9cc;font-family:` + appFontFamily + `,sans-serif}*{box-sizing:border-box}</style><script>` + strings.ReplaceAll(string(script), "</script", `<\/script`) + `</script>`
	})
	return toolHTMLPrefix.value + html
}

// toolHTMLView takes the arguments the caller already decoded: this runs inside
// the render pass, where decoding the same JSON again would repeat every frame.
func (a *desktop) toolHTMLView(t *conversation, key string, args, result map[string]any) {
	html := str(args, "html")
	if html == "" {
		html = str(result, "html")
	}
	if html == "" {
		html = str(result, "source")
	}
	if html == "" {
		return
	}
	a.previewView(previewRequest{Key: t.ID + ":" + key, Kind: "html", Source: html})
	ui.Row().Style(style.Gap(gapField)).Children(func() {
		flat(locales.Text("导出 HTML")).OnClick(func() { a.exportHTML("preview.html", html) })
		flat(locales.Text("在浏览器打开")).OnClick(func() { a.openHTMLPreview(t.Workspace, html) })
	})
}
