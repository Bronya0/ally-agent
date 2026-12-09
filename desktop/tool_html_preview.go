// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"ally-dev/resources"
	"encoding/base64"

	"strings"
	"sync"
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
func (a *desktop) toolHTMLView(t *conversation, m map[string]any, args map[string]any) {
	html := str(args, "html")
	if html == "" {
		html = str(toolResult(m), "html")
	}
	if html == "" {
		return
	}
	a.previewView(previewRequest{Key: t.ID + ":" + str(m, "toolCallId"), Kind: "html", Source: html})
}
