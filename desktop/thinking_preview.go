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
	const keep = 48
	text := st.thinkingPreview + delta
	start := len(text)
	for i := 0; i < keep && start > 0; i++ {
		_, n := utf8.DecodeLastRuneInString(text[:start])
		start -= n
	}
	line := strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return ' '
		}
		return r
	}, text[start:])
	if start > 0 {
		line = "…" + line
	}
	st.thinkingPreview = line
}
