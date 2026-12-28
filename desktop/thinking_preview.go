// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

func (a *desktop) syncThinkingPreview() {
	if a.core != nil {
		a.core.SetNativeThinkingPreview(a.prefs.ShowThinking)
	}
	if a.prefs.ShowThinking {
		return
	}
	clearPreview := func(t *conversation) {
		if t != nil && t.UI != nil && t.UI.thinkingPreview != "" {
			t.UI.thinkingPreview = ""
			t.publishActivity()
		}
	}
	for _, t := range a.tabs {
		clearPreview(t)
	}
	for _, t := range a.openSessions {
		clearPreview(t)
	}
}

func (st *chatUI) resetThinking() {
	st.ThinkingBytes = 0
	st.thinkingPreview = ""
}

func (st *chatUI) resetCompactThinking() {
	st.CompactThinking = 0
	st.thinkingPreview = ""
}

// Called once per coalesced progress event, never per token or paint. This
// single line is ephemeral: no Markdown, transcript rows or saved messages.
func (a *desktop) updateThinkingPreview(st *chatUI, p map[string]any) {
	delta := str(p, "reasoningPreview")
	if !a.prefs.ShowThinking || delta == "" {
		st.thinkingPreview = ""
		return
	}
	// Bound the retained tail, not the visible line. MyGo clips the start
	// to the actual available width, including after a resize.
	const maxBytes = 512
	line := strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return ' '
		}
		return r
	}, delta)
	text := st.thinkingPreview + line
	if len(text) > maxBytes {
		start := len(text) - maxBytes
		for start < len(text) && !utf8.RuneStart(text[start]) {
			start++
		}
		text = text[start:]
	}
	st.thinkingPreview = text
}
