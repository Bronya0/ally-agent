// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"strings"
	"testing"

	"ally-dev/locales"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The receipt counts what was actually replaced, which is not always what the
// model asked for, so a finished card reads it instead of the arguments. The
// header keeps the receipt counts even when the request is expanded.
func TestMicrocompactSummaryReadsTheReceipt(t *testing.T) {
	cases := []struct {
		name string
		m    map[string]any
		args map[string]any
		want string
	}{
		{
			name: "receipt wins over the request",
			m:    map[string]any{"body": "// micro_compact | cleared=20 | turns=3 | freed=17023 | context=62744 | id=ab3"},
			args: map[string]any{"trims": []any{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}},
			want: "20 items · freed 17k",
		},
		{
			name: "a completed clear can free zero tokens",
			m:    map[string]any{"body": "// micro_compact | cleared=2 | turns=0 | freed=0 | context=62744"},
			want: "2 items · freed 0k",
		},
		{
			name: "a refused call says why",
			m:    map[string]any{"body": `// micro_compact | cleared=0 | note="nothing cleared: 3 of 10 results since the last clear, 7 more needed"`},
			args: map[string]any{"trims": []any{1, 2, 3}},
			want: "nothing cleared: 3 of 10 results since the last clear, 7 more needed",
		},
		{
			name: "unmatched and skipped ids stay visible",
			m:    map[string]any{"body": "// micro_compact | cleared=2 | turns=0 | freed=800 | context=5000 | unknown=1 | skipped=1"},
			want: "2 items · freed 0.8k · 1 unknown · 1 skipped",
		},
		{
			name: "receipts written before the rename still count",
			m:    map[string]any{"body": "// microcompact | cleared=2 | freed=1500 | context=9000"},
			want: "2 items · freed 2k",
		},
		{
			name: "a running call counts IDs across groups",
			m:    map[string]any{"args": `{"trims":[{"ids":["r1","c2"],"reason":"done"},{"ids":["r3"],"reason":"other"}]}`},
			want: "3 items",
		},
		{
			name: "a running call counts its own request",
			args: map[string]any{"trims": []any{1, 2, 3}},
			want: "3 items",
		},
		{
			name: "a half-streamed request shows no count",
			args: map[string]any{"trims": []any{1}, "_raw": `{"trims":[{"id":"call_`},
			want: "",
		},
		{
			name: "a body that is not a receipt shows nothing",
			m:    map[string]any{"body": "some other output"},
			want: "",
		},
	}
	for _, tc := range cases {
		if tc.m == nil {
			tc.m = map[string]any{}
		}

		if got := microcompactSummary(tc.m, tc.args); got != tc.want {
			t.Fatalf("%s: summary = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestMicrocompactCardUsesResultEventReceipt(t *testing.T) {
	a := &desktop{}
	conv := &conversation{}
	a.applyToolEvent(conv, "tool:start", map[string]any{
		"toolCallId": "compact", "name": "micro_compact",
		"args": `{"trims":[{"id":"r1","reason":"done"},{"id":"r2","reason":"done"},{"id":"r3","reason":"done"}]}`,
	})
	const receipt = "// micro_compact | cleared=2 | turns=1 | freed=17023 | context=62744 | unknown=1"
	a.applyToolEvent(conv, "tool:result", map[string]any{
		"toolCallId": "compact", "name": "micro_compact", "result": receipt,
	})
	m := conv.Messages[0]
	summary := microcompactSummary(m, parseToolArgs(str(m, "args")))
	if want := "2 items · freed 17k · 1 unknown"; summary != want {
		t.Fatalf("completed summary = %q, want %q", summary, want)
	}
	if tip := toolSummaryTip("micro_compact", summary, m); tip != receipt {
		t.Fatalf("tooltip = %q, want receipt %q", tip, receipt)
	}
}

func TestMicrocompactCardTogglesOriginalArguments(t *testing.T) {
	for _, name := range []string{"micro_compact", "microcompact"} {
		t.Run(name, func(t *testing.T) {
			conv := &conversation{ID: "compact"}
			a := &desktop{tabs: []*conversation{conv}, prefs: defaultPrefs()}
			const raw = `{"trims":[{"id":"r1","reason":"已验证接口"},{"id":"r2","reason":"保留结论"}]}`
			a.applyToolEvent(conv, "tool:start", map[string]any{"name": name, "toolCallId": "mc", "args": raw})
			a.applyToolEvent(conv, "tool:result", map[string]any{"name": name, "toolCallId": "mc", "result": "// micro_compact | cleared=1 | freed=1024 | unknown=1"})
			tt := ui.NewTester(func() {
				c := ui.Current()
				c.SetTheme(a.theme())
				c.DisableAnimations()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { a.chatMessages(conv, 0) })
			}, 800, 600)
			defer tt.Close()
			for i := 0; i < 3; i++ {
				if i > 0 {
					if err := tt.Click("工具详情 mc"); err != nil {
						t.Fatal(err)
					}
				}
				if tt.HasExactText(locales.Text("参数")) {
					t.Fatal("unexpected heading above microcompact JSON")
				}
				text := strings.Join(tt.Texts(), " ")
				for _, part := range []string{"trims", "r1", "已验证接口", "r2", "保留结论"} {
					if strings.Contains(text, part) != (i == 1) {
						t.Fatalf("step %d: %s", i, text)
					}
				}
				if !strings.Contains(text, "1 unknown") || str(conv.Messages[0], "args") != raw {
					t.Fatalf("receipt or request changed: %s", text)
				}
			}
		})
	}
}
