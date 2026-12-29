// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"fmt"
	"testing"

	backend "ally-dev/internal/app"
	"ally-dev/locales"
	"github.com/egoist/mygo/ui"
)

func TestHomeComposerStatusBadgesStayTogetherAtRight(t *testing.T) {
	chat := &conversation{ID: "home-footer", Workspace: t.TempDir(), ContextTokens: 23500}
	st := chat.uiState()
	st.FooterLoaded, st.GitLoaded = true, true
	st.Git = backend.GitStatus{IsMultiRepo: true, Added: 2, Repos: make([]backend.GitRepoItem, 8)}
	a := &desktop{prefs: defaultPrefs(), sshAllowed: map[string][]string{chat.Workspace: {"node"}}}
	tt := ui.NewTester(func() {
		ui.Current().SetTheme(a.theme())
		ui.Current().DisableAnimations()
		a.composer(chat)
	}, 736, 400)
	t.Cleanup(tt.Close)
	ssh, sshOK := tt.Find(locales.Text("SSH 授权"))
	git, gitOK := tt.AccessByRole(ui.RoleMenuButton, locales.Text("查看 Git 改动")+" · 8 repos")
	meter, meterOK := tt.Find(locales.Text("上下文占用（点击查看明细）"))
	if !sshOK || !gitOK || !meterOK {
		t.Fatalf("footer controls missing: %v", tt.Texts())
	}
	if gap := git.Bounds.X - (ssh.X + ssh.W); gap < 0 || gap > gapField {
		t.Fatalf("SSH and Git should form one right-aligned status group, gap=%v", gap)
	}
	if gap := meter.X - (git.Bounds.X + git.Bounds.W); gap < 0 || gap > gapField {
		t.Fatalf("status group should end beside the context meter, gap=%v", gap)
	}
}

func TestCrowdedComposerFooterStaysInsideInput(t *testing.T) {
	model := backend.ModelConfig{ProviderName: "OpenRouter", Model: "anthropic/claude-sonnet-long-model-name", ContextWindow: 512_000}
	chat := &conversation{ID: "composer-width", Workspace: t.TempDir(), Model: modelOption(model), ModelRef: modelIdentityPtr(model),
		Reasoning: "max", ContextTokens: 32_400, ExtraRoots: []string{"one", "two"}}
	state := chat.uiState()
	state.FooterLoaded, state.GitLoaded = true, true
	state.Git = backend.GitStatus{IsRepo: true, Branch: "修复上下文记录和压缩流程的测试版本", Ahead: 15, Behind: 3, Added: 28, Modified: 63, Deleted: 9}
	a := &desktop{prefs: defaultPrefs(), config: backend.ConfigState{Models: []backend.ModelConfig{model}},
		sshAllowed: map[string][]string{chat.Workspace: {"work-node"}}}
	a.tasksF.data.change(func(data *taskViewData) {
		data.services = []backend.ServiceInfo{{Status: "running"}}
		data.tasks = []backend.ScheduledTask{{Running: true}}
	})

	tt := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		c.DisableAnimations()
		a.composer(chat)
	}, 810, 500)
	t.Cleanup(tt.Close)

	meterLabel := locales.Text("上下文占用（点击查看明细）")
	inputLabel := locales.Text("消息输入框")
	newLabel := locales.Text("新建会话")
	gitLabel := locales.Text("查看 Git 改动") + " · " + state.Git.Branch
	find := func(label string) ui.Rect {
		t.Helper()
		box, ok := tt.Find(label)
		if !ok || box.W <= 0 || box.H <= 0 {
			t.Fatalf("%q is missing: %v", label, box)
		}
		return box
	}
	gitBox := func() ui.Rect {
		t.Helper()
		button, ok := tt.AccessByRole(ui.RoleButton, gitLabel)
		if !ok {
			t.Fatal("the Git action is not visible to keyboard and assistive technology")
		}
		return button.Bounds
	}
	checkMeter := func() ui.Rect {
		t.Helper()
		input, meter := find(inputLabel), find(meterLabel)
		delta := meter.X + meter.W - (input.X + input.W)
		if delta < -0.5 || delta > 0.5 || meter.X < input.X {
			t.Errorf("meter not pinned inside the right edge: meter=%v input=%v", meter, input)
		}
		if !tt.HasExactText("6% 32.4k") {
			t.Error("context percentage and token count should remain visible")
		}
		return meter
	}
	sameRow := func(first, second ui.Rect) {
		t.Helper()
		if delta := first.Center().Y - second.Center().Y; delta < -0.5 || delta > 0.5 {
			t.Errorf("toolbar wrapped instead of staying on one line: %v vs %v", first, second)
		}
	}
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	gitSnapshot := state.Git
	state.GitLoaded, state.Git = false, backend.GitStatus{}
	chat.publishFooter()
	tt.Frame()
	anchor := find(locales.Text("思考强度"))
	for _, update := range []backend.GitStatus{{IsRepo: true, Branch: gitSnapshot.Branch}, gitSnapshot} {
		state.GitLoaded, state.Git = true, update
		chat.publishFooter()
		tt.Frame()
		if next := find(locales.Text("思考强度")); !nearWidth(next.X, anchor.X) {
			t.Fatalf("Git refresh displaced the reasoning control: %v -> %v", anchor, next)
		}
	}
	click(inputLabel)
	tt.Type("draft text")
	tt.Resize(320, 500)
	if chat.Draft != "draft text" || !tt.Focused(inputLabel) {
		t.Fatal("resizing lost the draft or input focus")
	}

	pinned := checkMeter()
	lane, ok := tt.AccessByRole(ui.RoleScroll, "")
	if !ok || lane.Bounds.Y != pinned.Y || lane.Bounds.H != pinned.H {
		t.Errorf("the scrolling lane reserves extra space below the controls: lane=%v meter=%v", lane.Bounds, pinned)
	}
	first := find(newLabel)
	sameRow(first, pinned)
	tt.Scroll(first.Center(), 2000, 0)
	git := gitBox()
	sameRow(git, pinned)
	if git.X < find(inputLabel).X || git.X+git.W > pinned.X {
		t.Fatalf("the scrolled Git action was not fully inside the lane: %v (meter %v)", git, pinned)
	}
	click(gitLabel)
	if !a.filesF.GitOpen.Peek() {
		t.Fatal("scrolling did not make the Git action clickable")
	}
	if checkMeter() != pinned {
		t.Fatal("the context badge moved while scrolling the tools")
	}
	click(meterLabel)
	if !state.ContextOpen.Peek() {
		t.Fatal("the pinned context badge did not open its details")
	}
	tt.Key(0, ui.KeyEscape)

	// The native focus reveal makes an offscreen action reachable without a mouse.
	tt.Scroll(git.Center(), -2000, 0)
	click(inputLabel)
	for range 20 {
		if tt.Focused(gitLabel) {
			break
		}
		tt.Key(0, ui.KeyTab)
	}
	if !tt.Focused(gitLabel) {
		t.Fatal("the scrolled toolbar action was not reachable by Tab")
	}
	got := gitBox()
	if got.X < find(inputLabel).X || got.X+got.W > pinned.X {
		t.Errorf("keyboard focus did not reveal the Git action: git=%v meter=%v", got, pinned)
	}

	chat.Messages = []map[string]any{{"role": "user", "content": "A message"}}
	chat.publishChatRows()
	tt.Resize(900, 500)
	wide := checkMeter()
	modelLabel := a.modelLabelWithSource(chat.Model, chat.ModelRef)
	modelControl, ok := tt.AccessByRole(ui.RoleMenuButton, modelLabel)
	if !ok || modelControl.Bounds.W < 215 || tt.HasExactText(short(modelLabel, 34)) {
		t.Errorf("the long model was truncated before using the spare width: %v", modelControl.Bounds)
	}
	wideGit := gitBox()
	sameRow(find(newLabel), wide)
	sameRow(wideGit, wide)
	if gap := wide.X - (wideGit.X + wideGit.W); gap < 0 || gap > gapField {
		t.Errorf("Git badge should sit next to the right-aligned meter, not leave an empty gap: %v", gap)
	}
	tt.Frame()
	if next := gitBox(); !nearWidth(next.X, wideGit.X) {
		t.Errorf("Git action jumped after the toolbar was painted: %v -> %v", wideGit, next)
	}
	// A short model still uses its natural width; spare room belongs
	// before the badges, not in a needlessly stretched model button.
	chat.Model, chat.ModelRef = "OpenRouter / short", nil
	chat.publishFooter()
	tt.Frame()
	tt.Frame()
	service := find(fmt.Sprintf(locales.Text("后台服务 · 运行中 %d"), 1))
	terminal := find(locales.Text("在终端中打开工作区"))
	if service.X-(terminal.X+terminal.W) <= gapField {
		t.Error("the status badges stayed with the left actions instead of using the free width")
	}
}
