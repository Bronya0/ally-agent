package desktop

import (
	"testing"

	backend "ally-dev/internal/app"
	"ally-dev/locales"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestWelcomeToolsShareOnePopover(t *testing.T) {
	model := backend.ModelConfig{ProviderName: "Work", Model: "a-long-model-name-for-the-narrow-toolbar"}
	conv := &conversation{ID: "welcome-switch", Workspace: t.TempDir(), Model: modelOption(model), ModelRef: modelIdentityPtr(model), Reasoning: "high"}
	// The compact footer no longer has redundant task badges. Use a real
	// repository status to keep the intended horizontal overflow scenario.
	st := conv.uiState()
	st.GitLoaded = true
	st.Git = backend.GitStatus{IsRepo: true, Branch: "feature/long-branch-name-for-overflow", Added: 3, Modified: 6}
	a := &desktop{page: "chat", prefs: defaultPrefs(), tabs: []*conversation{conv}, skills: []backend.SkillDefinition{{Name: "demo-skill"}},
		mcpServers: []map[string]any{{"name": "demo.host", "status": "connected", "tools": []any{map[string]any{"name": "lookup", "disabled": true}}}},
		config:     backend.ConfigState{Models: []backend.ModelConfig{model}}}
	tt := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		c.DisableAnimations()
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { a.chatColumn(c.Size().Get().Width) })
	}, 320, 620)
	t.Cleanup(tt.Close)
	click := func(label string) {
		t.Helper()
		if err := tt.Click(locales.Text(label)); err != nil {
			t.Fatal(err)
		}
	}
	visible := func(label string) bool {
		_, ok := tt.Find(locales.Text(label))
		return ok
	}
	tools, ok := tt.AccessByRole(ui.RoleButton, locales.Text("工具"))
	if !ok || tools.Offscreen {
		t.Fatal("tools cannot be reached at the start of the composer toolbar")
	}
	if tools.Bounds.W > 27 || tools.Bounds.W < 25 {
		t.Fatalf("tools trigger must fit in one 26-DIP icon slot, got width %v", tools.Bounds.W)
	}
	// Tools should travel with the existing controls when the footer scrolls,
	// instead of floating independently above the message field.
	tt.Scroll(tools.Bounds.Center(), 2000, 0)
	if item, found := tt.AccessByRole(ui.RoleButton, locales.Text("工具")); found && !item.Offscreen {
		t.Fatal("tools stayed behind when the composer toolbar scrolled")
	}
	tt.Scroll(tools.Bounds.Center(), -2000, 0)
	click("工具")
	click("MCP 工具池")
	if !visible("管理 MCP 服务") {
		t.Fatal("the MCP section did not open")
	}
	toggle := func(name string) {
		t.Helper()
		control, ok := tt.AccessByRole(ui.RoleSwitch, name)
		if !ok {
			t.Fatalf("missing %s", name)
		}
		tt.ClickAt(control.Bounds.Center())
		tt.Frame()
	}
	toggle("lookup")
	if !conv.ToolOverrides[backend.McpOverrideKey("demo.host", "lookup")] {
		t.Fatalf("MCP override missing: %v", conv.ToolOverrides)
	}
	click("技能")
	if visible("管理 MCP 服务") || !visible("管理技能") {
		t.Fatal("selecting skills did not replace the MCP section")
	}
	toggle("demo-skill")
	if len(a.enabledSkillNames(conv)) != 0 || a.skillDisabled("demo-skill") {
		t.Fatal("skill override did not stay local")
	}
	click("跟随全局（启用）")
	if control, ok := tt.AccessByRole(ui.RoleSwitch, "demo-skill"); !ok || !control.Checked {
		t.Fatal("reset did not restore the mounted skill switch")
	}
	if len(a.enabledSkillNames(conv)) != 1 || len(conv.ToolOverrides) != 1 {
		t.Fatal("inherit failed to clear only the skill override")
	}
	click("内置工具")
	if visible("管理技能") || !visible("管理内置工具") {
		t.Fatal("selecting built-in tools did not replace skills")
	}
	click("搜索")
	tt.Type("edit")
	tt.Frame()
	toggle(builtinToolLabel("edit"))
	if enabled, ok := conv.ToolOverrides["edit"]; !ok || enabled {
		t.Fatalf("filtered edit override failed: %v", conv.ToolOverrides)
	}
	tt.Key(0, ui.KeyEscape)
	if visible("管理内置工具") || visible("MCP 工具池") {
		t.Fatal("Escape did not dismiss welcome details")
	}
	click("工具")
	click("内置工具")
	click("管理内置工具")
	if visible("管理内置工具") || !a.contextToolsOpen || a.settings.Modules["settingsGeneral"] != settingsGeneralSection("上下文") {
		t.Fatal("manage did not dismiss the popover and focus the built-in tools section")
	}
}

func TestWelcomeMovesSameComposerAfterFirstMessage(t *testing.T) {
	conv := &conversation{ID: "welcome-composer"}
	a := &desktop{page: "chat", prefs: defaultPrefs(), tabs: []*conversation{conv}}
	tt := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		c.DisableAnimations()
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { a.chatColumn(c.Size().Get().Width) })
	}, 620, 500)
	t.Cleanup(tt.Close)
	input := locales.Text("消息输入框")
	title := locales.Text("Ally 今天有什么能帮你的？")
	if err := tt.Click(input); err != nil {
		t.Fatal(err)
	}
	tt.Type("AB")
	tt.Key(0, ui.KeyLeft)
	if !tt.HasExactText(title) || conv.Draft != "AB" {
		t.Fatal("typing moved the composer out of the home view")
	}

	// Publishing the first real row must change only layout. A detached
	// editor loses either focus or the caret position inside its draft.
	conv.Messages = append(conv.Messages, map[string]any{"role": "user", "content": "submitted"})
	conv.publishChatRows()
	tt.Frame()
	if tt.HasExactText(title) || !tt.Focused(input) {
		t.Fatal("leaving home did not preserve the focused composer")
	}
	tt.Type("X")
	if conv.Draft != "AXB" {
		t.Fatalf("draft/caret was lost in the transition: %q", conv.Draft)
	}
}
