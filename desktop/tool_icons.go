// SPDX-License-Identifier: GPL-3.0-only
package desktop

import "github.com/egoist/mygo/ui"

// Transcript glyphs are drawn on a 16 DIP grid rather than shrinking the
// larger navigation artwork. Keep details clear of the outer silhouette.
const compactToolIconSize = 16

var compactToolIcons = func() map[string]*ui.SVG {
	paths := map[string]string{
		"book":        `<path d="M8 4C6 2.5 4 2.5 2 3.5v10c2-1 4-1 6 .5 2-1.5 4-1.5 6-.5v-10C12 2.5 10 2.5 8 4zM8 4v10"/>`,
		"fileplus":    `<rect x="2.5" y="2.5" width="11" height="11" rx="2"/><path d="M8 5v6M5 8h6"/>`,
		"edit":        `<path d="m3 10 7.5-7.5 3 3L6 13H3zM9 4l3 3"/>`,
		"trash":       `<path d="M2.5 4.5h11M6 4.5v-2h4v2M4 4.5l.8 9h6.4l.8-9M8 7.5v3"/>`,
		"terminal":    `<rect x="2" y="3" width="12" height="10" rx="1.5"/><path d="m5 6 2 2-2 2m4 0h2"/>`,
		"search":      `<circle cx="6.5" cy="6.5" r="4"/><path d="m9.5 9.5 4 4"/>`,
		"list":        `<path d="M5.5 4h8M5.5 8h8M5.5 12h8M2.5 4h.1M2.5 8h.1M2.5 12h.1"/>`,
		"globe":       `<circle cx="8" cy="8" r="5.75"/><ellipse cx="8" cy="8" rx="2.6" ry="5.75"/><path d="M2.5 8h11"/>`,
		"calculator":  `<rect x="3.5" y="1.75" width="9" height="12.5" rx="1.5"/><path d="M5.75 5h4.5M6 9h.1M10 9h.1M6 12h.1M10 12h.1"/>`,
		"tasks":       `<path d="m2 4 1.5 1.5L6 3M8.5 4.5h5.5M2 10.5l1.5 1.5L6 9.5M8.5 11h5.5"/>`,
		"skills":      `<path d="m8 2.5 6 3.5-6 3.5L2 6zM2 10l6 3.5 6-3.5"/>`,
		"plugins":     `<path d="M6 2.5v3M10 2.5v3M4 5.5h8v2a4 4 0 0 1-8 0zM8 11.5v2.5"/>`,
		"chat-bubble": `<path d="M2.5 3h11v8H7l-4.5 3zM5.5 7h5"/>`,
		"robot":       `<rect x="2.5" y="5" width="11" height="8" rx="2"/><path d="M8 2.5V5M5.5 9h.1M10.5 9h.1"/>`,
		"server":      `<rect x="2" y="2.5" width="12" height="4" rx="1.25"/><rect x="2" y="9.5" width="12" height="4" rx="1.25"/><path d="M5 4.5h.1M5 11.5h.1"/>`,
		"clock":       `<circle cx="8" cy="8" r="5.75"/><path d="M8 4.5V8l2.5 1.5"/>`,
		"transfer":    `<path d="M5 13.5v-11m-3 3 3-3 3 3M11 2.5v11m-3-3 3 3 3-3"/>`,
		"camera":      `<path d="M2 5h3l1-2h4l1 2h3v8H2z"/><circle cx="8" cy="9" r="2.25"/>`,
		"browser":     `<rect x="2" y="3" width="12" height="10" rx="1.5"/><path d="M2 6.5h12"/>`,
		"spark":       `<path d="M8 2 9.75 6.25 14 8l-4.25 1.75L8 14l-1.75-4.25L2 8l4.25-1.75z"/>`,
		"hourglass":   `<path d="M4 2.5h8M4 13.5h8M4.5 2.5v2L8 8l-3.5 3.5v2M11.5 2.5v2L8 8l3.5 3.5v2"/>`,
		"image":       `<rect x="2" y="2.5" width="12" height="11" rx="1.5"/><path d="m2.5 11 4-4 3 3 2-2 2 2"/>`,
		"purify":      `<path d="M6 3.5C5 5.5 2 8 2 10.25a4 4 0 0 0 8 0C10 8 7 5.5 6 3.5z"/><path fill="currentColor" stroke="none" d="M12 1Q12.5 3.5 15 4Q12.5 4.5 12 7Q11.5 4.5 9 4Q11.5 3.5 12 1z"/>`,
		"code":        `<path d="m5.5 4.5-3.5 3.5 3.5 3.5m5-7 3.5 3.5-3.5 3.5"/>`,
		"ssh":         `<rect x="2" y="2.5" width="12" height="8" rx="1.5"/><path d="M8 10.5v3M5 13.5h6M5 6.5h6"/>`,
		"toolbox":     `<rect x="2" y="5" width="12" height="8.5" rx="1.5"/><path d="M5.5 5V2.5h5V5M2 8.5h12"/>`,
	}
	icons := make(map[string]*ui.SVG, len(paths))
	for name, path := range paths {
		icons[name] = ui.MustParseSVG([]byte(`<svg width="16" height="16" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round">` + path + `</svg>`))
	}
	return icons
}()
