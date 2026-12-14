// SPDX-License-Identifier: GPL-3.0-only
//
// Copyright (C) 2026 tangssst <tangssst@qq.com>
// GitHub: https://github.com/Bronya0/ally-agent
//
// This file is part of ally-agent, licensed under the GNU General Public
// License v3. See the LICENSE file for details.
package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	toolshared "ally-dev/internal/tools/shared"
)

func TestCreateOverwriteDefaultsFalse(t *testing.T) {
	for _, tc := range []struct {
		name string
		base string
	}{
		{"create", `"path":"a.txt","content":"x"`},
		{"remote_create_file", `"alias":"host","path":"/a.txt","content":"x"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, c := range []struct {
				field     string
				overwrite bool
				wantErr   bool
			}{{"", false, false}, {`,"overwrite":null`, false, false}, {`,"overwrite":false`, false, false}, {`,"overwrite":true`, true, false}, {`,"overwrite":"yes"`, false, true}} {
				var req any
				if tc.name == "create" {
					req = &CreateFileRequest{}
				} else {
					req = &RemoteCreateFileRequest{}
				}
				err, _ := decodeToolArguments(tc.name, []byte("{"+tc.base+c.field+"}"), req)
				if (err != nil) != c.wantErr {
					t.Fatalf("overwrite field %q: error=%v, want error=%v", c.field, err, c.wantErr)
				}
				if err != nil {
					continue
				}
				var got bool
				switch r := req.(type) {
				case *CreateFileRequest:
					got = r.Overwrite
				case *RemoteCreateFileRequest:
					got = r.Overwrite
				}
				if got != c.overwrite {
					t.Fatalf("overwrite field %q decoded to %v, want %v", c.field, got, c.overwrite)
				}
			}
		})
	}
}

func TestDisabledBuiltinFollowsInjectedTools(t *testing.T) {
	a := &App{}
	cfg := ConfigState{}
	existing := withBuiltinToolAvailability(context.Background(), a.buildToolsForSession("existing", cfg))
	cfg.DisabledTools = []string{"CALCULATE"}
	fresh := withBuiltinToolAvailability(context.Background(), a.buildToolsForSession("fresh", cfg))
	child := withBuiltinToolAvailability(existing, a.subagentTools(cfg))
	for _, tc := range []struct {
		name    string
		ctx     context.Context
		allowed bool
	}{
		{"existing", existing, true}, {"fresh", fresh, false},
		{"child", child, false}, {"stateless", context.Background(), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := a.executeTool(tc.ctx, cfg, "s", "calculate", []byte(`{"purpose":"计算表达式","expression":"1+1"}`))
			if result.OK != tc.allowed {
				t.Fatalf("allowed=%v result=%+v", tc.allowed, result)
			}
			if !tc.allowed && (result.ErrorCode != "E_TOOL_DISABLED" || !strings.Contains(result.Error, "已禁用")) {
				t.Fatalf("missing disabled-tool message: %+v", result)
			}
		})
	}
}

// TestEditRejectsChangeWithoutNewText pins the rule the declaration states: a
// change that omits newText fails at the argument gate instead of quietly
// replacing the matched text with nothing. An explicit empty string is still the
// documented way to delete, and must keep working.
func TestEditRejectsChangeWithoutNewText(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	original := []byte("alpha\nbeta\n")
	if err := os.WriteFile(filepath.Join(dir, "sample.txt"), original, 0o600); err != nil {
		t.Fatal(err)
	}
	app := newIsolatedTestApp(t)
	cfg := ConfigState{Workspace: dir}
	ctx := context.Background()
	path := filepath.Join(dir, "sample.txt")

	missing := app.executeTool(ctx, cfg, "s-1", "edit",
		[]byte(`{"path":"sample.txt","changes":[{"oldText":"alpha"}]}`))
	// The change schema requires newText, so the argument gate refuses the call
	// before the edit handler runs.
	if missing.OK || missing.ErrorCode != "E_BAD_ARGS" {
		t.Fatalf("a change without newText must fail, got ok=%v code=%q err=%q", missing.OK, missing.ErrorCode, missing.Error)
	}
	if !strings.Contains(missing.Error, "newText") {
		t.Fatalf("the rejection must name newText, got %q", missing.Error)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != string(original) {
		t.Fatalf("the file must stay untouched, got %q err=%v", got, err)
	}

	deleted := app.executeTool(ctx, cfg, "s-1", "edit",
		[]byte(`{"path":"sample.txt","changes":[{"oldText":"alpha\n","newText":""}]}`))
	if !deleted.OK {
		t.Fatalf("an explicit empty newText must still delete text, got %q", deleted.Error)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "beta\n" {
		t.Fatalf("expected the first line to be deleted, got %q err=%v", got, err)
	}
}

// TestSuggestItemsAreRepairedNotRejected pins what a repairable suggest call
// does now: an item a couple of runes over the declared limit, a blank entry or
// one item too many comes back as a usable chip row (clipped, blanks dropped,
// extras ignored). It used to lose every chip and show the user a raw argument
// error over a character count the model cannot get right.
func TestSuggestItemsAreRepairedNotRejected(t *testing.T) {
	t.Parallel()
	app := newIsolatedTestApp(t)
	cfg := ConfigState{Workspace: t.TempDir()}
	ctx := context.Background()

	args, err := json.Marshal(map[string]any{"items": []string{
		strings.Repeat("x", toolshared.MaxSuggestItemChars+2),
		"   ",
		"second",
		"third",
		"fourth",
		"fifth",
	}})
	if err != nil {
		t.Fatal(err)
	}
	res := app.executeTool(ctx, cfg, "s-1", "suggest", args)
	if !res.OK {
		t.Fatalf("a repairable suggest call must go through, got ok=%v code=%q err=%q", res.OK, res.ErrorCode, res.Error)
	}
	data, ok := res.Data.(map[string]any)
	if !ok {
		t.Fatalf("unexpected result shape: %#v", res.Data)
	}
	items, _ := data["items"].([]string)
	if len(items) != toolshared.MaxSuggestItems {
		t.Fatalf("the blank and the extra item must be dropped, got %d items: %q", len(items), items)
	}
	longest := items[0]
	if n := utf8.RuneCountInString(longest); n != toolshared.MaxSuggestItemChars {
		t.Fatalf("the over-long item must be clipped to %d runes, got %d (%q)", toolshared.MaxSuggestItemChars, n, longest)
	}
	if !strings.HasSuffix(longest, "…") {
		t.Fatalf("a clipped item must end with an ellipsis, got %q", longest)
	}

	// Nothing usable left is still a failure: a call that would render an empty
	// chip row must not pass as a success.
	if empty := app.executeTool(ctx, cfg, "s-1", "suggest", []byte(`{"items":["  "]}`)); empty.OK {
		t.Fatal("a call with no usable item must fail, got ok=true")
	}
}

// TestRepairAskArgsClipsDisplayText keeps the question card alive when the model
// overshoots a display bound: the label and description are clipped, while ids
// and the other option fields arrive untouched because the answer resolver
// matches on the ids.
func TestRepairAskArgsClipsDisplayText(t *testing.T) {
	raw, err := json.Marshal(map[string]any{
		"questions": []any{map[string]any{
			"question": "pick one",
			"id":       "q1",
			"options": []any{
				map[string]any{"label": strings.Repeat("a", toolshared.MaxAskOptionLabelChars+5), "description": "d", "id": "o1"},
				map[string]any{"label": "b", "description": strings.Repeat("d", toolshared.MaxAskOptionDescriptionChars+5), "id": "o2", "recommended": true},
			},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	fixed, ok := repairAskArgs(raw)
	if !ok {
		t.Fatal("an over-long ask label must be repaired")
	}
	var decoded struct {
		Questions []struct {
			ID      string `json:"id"`
			Options []struct {
				ID          string `json:"id"`
				Label       string `json:"label"`
				Description string `json:"description"`
				Recommended bool   `json:"recommended"`
			} `json:"options"`
		} `json:"questions"`
	}
	if err := json.Unmarshal(fixed, &decoded); err != nil {
		t.Fatal(err)
	}
	question := decoded.Questions[0]
	if question.ID != "q1" || question.Options[0].ID != "o1" {
		t.Fatalf("ids must survive the repair, got question %q option %q", question.ID, question.Options[0].ID)
	}
	if n := utf8.RuneCountInString(question.Options[0].Label); n != toolshared.MaxAskOptionLabelChars {
		t.Fatalf("the label must be clipped to %d runes, got %d", toolshared.MaxAskOptionLabelChars, n)
	}
	if n := utf8.RuneCountInString(question.Options[1].Description); n != toolshared.MaxAskOptionDescriptionChars {
		t.Fatalf("the description must be clipped to %d runes, got %d", toolshared.MaxAskOptionDescriptionChars, n)
	}
	if !question.Options[1].Recommended {
		t.Fatal("other option fields must arrive untouched")
	}
}

// TestDisplayClippingRunsAfterTypeRepair guards the order inside the gate. A
// stringified payload is only unwrapped by the type repair, so clipping that runs
// first sees a string and clips nothing, leaving the gate to reject the call with
// exactly the error the clipping exists to remove.
func TestDisplayClippingRunsAfterTypeRepair(t *testing.T) {
	longItem := strings.Repeat("x", toolshared.MaxSuggestItemChars+2)
	items, err := json.Marshal(map[string]any{"items": "[\"" + longItem + "\"]"})
	if err != nil {
		t.Fatal(err)
	}
	var suggest struct {
		Items []string `json:"items"`
	}
	if err, _ := decodeToolArguments("suggest", items, &suggest); err != nil {
		t.Fatalf("a stringified items array must be repaired, got %v", err)
	}
	if len(suggest.Items) != 1 || utf8.RuneCountInString(suggest.Items[0]) != toolshared.MaxSuggestItemChars {
		t.Fatalf("expected one clipped item, got %q", suggest.Items)
	}

	inner, err := json.Marshal([]any{map[string]any{"question": "q", "options": []any{
		map[string]any{"label": strings.Repeat("a", toolshared.MaxAskOptionLabelChars+5), "description": "d"},
		map[string]any{"label": "b", "description": "d2"},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	questions, err := json.Marshal(map[string]any{"questions": string(inner)})
	if err != nil {
		t.Fatal(err)
	}
	var ask AskRequest
	if err, _ := decodeToolArguments("ask", questions, &ask); err != nil {
		t.Fatalf("a stringified questions array must be repaired, got %v", err)
	}
	if n := utf8.RuneCountInString(ask.Questions[0].Options[0].Label); n != toolshared.MaxAskOptionLabelChars {
		t.Fatalf("expected the label clipped to %d runes, got %d", toolshared.MaxAskOptionLabelChars, n)
	}
}

// TestRenderHTMLRejectsBlankAndOversizedTitle closes the other two schema
// promises the runtime ignored: a blank snippet rendered an empty card, and an
// over-long title reached the UI unfiltered.
func TestRenderHTMLRejectsBlankAndOversizedTitle(t *testing.T) {
	t.Parallel()
	app := newIsolatedTestApp(t)
	cfg := ConfigState{Workspace: t.TempDir()}
	ctx := context.Background()

	blank := app.executeTool(ctx, cfg, "s-1", "render_html", []byte(`{"html":"   "}`))
	// Whitespace-only html passes the schema's minLength, so this one still
	// comes from the handler; the over-long values below are caught by the
	// schema gate first.
	if blank.OK || blank.ErrorCode != "E_BAD_RENDER_HTML" {
		t.Fatalf("a blank snippet must be rejected, got ok=%v code=%q err=%q", blank.OK, blank.ErrorCode, blank.Error)
	}

	args, err := json.Marshal(map[string]string{
		"html":  "<b>x</b>",
		"title": strings.Repeat("t", toolshared.MaxRenderHTMLTitleChars+1),
	})
	if err != nil {
		t.Fatal(err)
	}
	if long := app.executeTool(ctx, cfg, "s-1", "render_html", args); long.OK || !strings.Contains(long.Error, "200") {
		t.Fatalf("an over-long title must be rejected by the declared limit, got ok=%v code=%q err=%q", long.OK, long.ErrorCode, long.Error)
	}

	if ok := app.executeTool(ctx, cfg, "s-1", "render_html", []byte(`{"html":"<b>x</b>","title":"fine"}`)); !ok.OK {
		t.Fatalf("a bounded snippet with a short title must render, got %q", ok.Error)
	}
}

// TestExecuteToolGatesEveryBuiltinTool is the guard against a schema that only
// exists in the prompt: each declared tool must run its declaration at the
// boundary, no matter which handler sits behind it. Undeclared arguments are
// dropped rather than fatal, so the proof is either a still-failing required
// parameter or a warning that names the stray key. A tool that accepted the key
// without naming it would mean the gate never ran for it.
func TestExecuteToolGatesEveryBuiltinTool(t *testing.T) {
	t.Parallel()
	app := newIsolatedTestApp(t)
	cfg := ConfigState{Workspace: t.TempDir()}
	for _, tool := range toolshared.Builtins() {
		if tool.Function == nil {
			continue
		}
		name := tool.Function.Name
		// 截图工具没有必填参数，缺参时仍会真的抓屏：在 macOS 上这会弹系统
		// 录屏权限请求并抓到用户屏幕。它的参数门禁由 orch_screenshot_test.go
		// 覆盖，这里不再跑真实抓屏。
		if name == "screenshot" {
			continue
		}
		t.Run(name, func(t *testing.T) {
			res := app.executeTool(context.Background(), cfg, "s-1", name, []byte(`{"allyUnknownArgument":1}`))
			if res.OK {
				for _, warning := range res.Warnings {
					if strings.Contains(warning, "allyUnknownArgument") {
						return
					}
				}
				t.Fatalf("%s accepted an undeclared argument without naming it", name)
			}
			if res.ErrorCode != "E_BAD_ARGS" {
				t.Fatalf("%s must still fail its required parameters, got ok=%v code=%q err=%q", name, res.OK, res.ErrorCode, res.Error)
			}
		})
	}
}

func TestServiceStartRequiresDescription(t *testing.T) {
	root := redirectAppStateDir(t)
	app := NewApp()
	cfg := ConfigState{Workspace: root}
	for _, description := range []any{nil, "", " \n\t ", strings.Repeat("中", toolshared.MaxServiceDescriptionChars+1)} {
		args := map[string]any{"action": "start", "command": "echo should-not-start"}
		if description != nil {
			args["description"] = description
		}
		raw, _ := json.Marshal(args)
		result := app.executeTool(context.Background(), cfg, "s", "service", raw)
		if result.OK || result.ErrorCode != "E_BAD_ARGS" || !strings.Contains(result.Error, "description") {
			t.Fatalf("invalid description %v reached process startup: %+v", description, result)
		}
	}
	// Direct callers also enforce the contract; valid Unicode at the maximum
	// length reaches the next (empty command) check rather than being rejected.
	for _, description := range []string{"", " \t ", strings.Repeat("中", toolshared.MaxServiceDescriptionChars+1)} {
		_, err := app.startServiceWithConfig(context.Background(), cfg, StartServiceRequest{Description: description, Command: "echo should-not-start"})
		if toolErrorCode(err) != "E_BAD_ARGS" {
			t.Fatalf("direct start bypassed description validation: %v", err)
		}
	}
	_, err := app.startServiceWithConfig(context.Background(), cfg, StartServiceRequest{Description: strings.Repeat("中", toolshared.MaxServiceDescriptionChars)})
	if toolErrorCode(err) != "E_BAD_COMMAND" {
		t.Fatalf("valid Unicode description rejected: %v", err)
	}
	if len(app.ListServices().Services) != 0 {
		t.Fatal("invalid requests created a service")
	}
}

func TestServiceTuningStaysInsideTheDeclaredBounds(t *testing.T) {
	app := NewApp()
	cfg := ConfigState{Workspace: t.TempDir()}
	ctx := context.Background()

	var stop BackgroundProcessRequest
	if err, warnings := decodeToolArguments("service", []byte(`{"action":"stop","id":"svc_missing","graceSeconds":10}`), &stop); err != nil || len(warnings) == 0 || stop.ID != "svc_missing" {
		t.Fatalf("obsolete stop field: %+v %v %v", stop, err, warnings)
	}
	acceptedRead := app.executeTool(ctx, cfg, "s-1", "service", []byte(`{"action":"read","id":"svc_missing","tailBytes":16384}`))
	if acceptedRead.ErrorCode == "E_BAD_ARGS" {
		t.Fatalf("a larger tail inside the bound must reach the service lookup, got %q", acceptedRead.Error)
	}

	tooLarge := app.executeTool(ctx, cfg, "s-1", "service", []byte(`{"action":"read","id":"svc_missing","tailBytes":40000}`))
	if tooLarge.ErrorCode != "E_BAD_ARGS" || !strings.Contains(tooLarge.Error, fmt.Sprintf("%d", toolshared.MaxServiceReadTailBytes)) {
		t.Fatalf("a tail above the clamp must be refused by name, got ok=%v code=%q err=%q", tooLarge.OK, tooLarge.ErrorCode, tooLarge.Error)
	}
}

// TestPlanToolVocabularyPassesTheGate pins the shapes the plan description
// teaches: the steps/finish vocabulary has to clear the strict gate — a gate that
// refused it would burn a model round on every plan call. The retired forms
// (todos, and the `next` parameter that the report replaced) are pinned below as
// gone on purpose, so no compat layer creeps back.
func TestPlanToolVocabularyPassesTheGate(t *testing.T) {
	t.Parallel()
	app := newIsolatedTestApp(t)
	cfg := ConfigState{Workspace: t.TempDir()}
	ctx := context.Background()

	// The plan is laid out first so the report has a title to resolve against:
	// a report naming a step the plan does not carry is a handler refusal, not a
	// gate refusal, and the two are asserted separately below.
	steps := app.executeTool(ctx, cfg, "s-1", "plan", []byte(`{"steps":["Read code","Run tests"]}`))
	if !steps.OK {
		t.Fatalf("plan steps must pass the gate, got code=%q err=%q", steps.ErrorCode, steps.Error)
	}

	for _, args := range []string{
		`{"finish":"Run tests"}`,
		// A blank value is not a source (the handler reads instead), so the
		// declaration has to let it through instead of failing the gate.
		`{"finish":""}`,
		`{"steps":[]}`,
		`{}`,
	} {
		if res := app.executeTool(ctx, cfg, "s-1", "plan", []byte(args)); !res.OK {
			t.Fatalf("plan %s must pass the gate, got code=%q err=%q", args, res.ErrorCode, res.Error)
		}
	}

	// A retired parameter is dropped with a warning instead of failing the call,
	// so nothing can quietly depend on it and the model still learns it is gone.
	for _, retired := range []string{
		`{"next":"Run tests"}`,
		`{"todos":[{"title":"Read code","status":"in_progress"}]}`,
	} {
		res := app.executeTool(ctx, cfg, "s-1", "plan", []byte(retired))
		if !res.OK {
			t.Fatalf("plan %s must still run, got code=%q err=%q", retired, res.ErrorCode, res.Error)
		}
		if len(res.Warnings) == 0 {
			t.Fatalf("plan %s must name the retired parameter", retired)
		}
	}

	// finish takes a step title and nothing else: a boolean, a number and an
	// object are all refused by the gate rather than decoded into a zero value
	// that would report nothing. The boolean shape is the one the tool used to
	// accept as "end the plan where it stands"; it stays refused on purpose, so no
	// compat path creeps back.
	for _, args := range []string{
		`{"finish":true}`,
		`{"finish":false}`,
		`{"finish":3}`,
		`{"finish":{"title":"Run tests"}}`,
		`{"finish":"` + strings.Repeat("x", toolshared.MaxPlanStepTitleChars+1) + `"}`,
	} {
		res := app.executeTool(ctx, cfg, "s-1", "plan", []byte(args))
		if res.OK || res.ErrorCode != "E_BAD_ARGS" {
			t.Fatalf("plan %s must be refused by the gate, got ok=%v code=%q err=%q", args, res.OK, res.ErrorCode, res.Error)
		}
	}

	// Two write sources in one call is a contract rejection from the handler, not
	// a schema violation: the declared properties stay independent.
	both := app.executeTool(ctx, cfg, "s-1", "plan", []byte(`{"steps":["a"],"finish":"a"}`))
	if both.OK || both.ErrorCode == "E_BAD_ARGS" {
		t.Fatalf("steps + finish must fail as a contract error, got ok=%v code=%q err=%q", both.OK, both.ErrorCode, both.Error)
	}

	// A misspelled field is dropped with a warning: the call runs, and the model
	// still learns which key it got wrong.
	typo := app.executeTool(ctx, cfg, "s-1", "plan", []byte(`{"step":["a"]}`))
	if !typo.OK {
		t.Fatalf("a misspelled field must not fail the call, got code=%q err=%q", typo.ErrorCode, typo.Error)
	}
	if len(typo.Warnings) == 0 || !strings.Contains(typo.Warnings[0], "step") {
		t.Fatalf("the misspelled field must be named in a warning, got %#v", typo.Warnings)
	}
}

// TestSubagentStepBudgetIsHeldToTheDeclaredMaximum: the cap the description
// states has to be the cap the gate enforces, otherwise a model can ask for an
// unbounded child loop.
func TestSubagentStepBudgetIsHeldToTheDeclaredMaximum(t *testing.T) {
	redirectAppStateDir(t)
	app := NewApp()
	res := app.executeTool(context.Background(), ConfigState{Workspace: t.TempDir()}, "s-1", "subagent",
		[]byte(`{"task":"noop","role":"tester","maxSteps":1001}`))
	if res.OK || res.ErrorCode != "E_BAD_ARGS" || !strings.Contains(res.Error, "1000") {
		t.Fatalf("maxSteps above the declared cap must be refused, got ok=%v code=%q err=%q", res.OK, res.ErrorCode, res.Error)
	}
}

func TestRemovedReadAndCommandFieldsFollowUnknownFieldRules(t *testing.T) {
	for _, tc := range []struct {
		name, args string
		request    any
	}{
		{"read", `{"files":[{"path":"a.txt"}],"path":"other.txt","paths":["another.txt"]}`, &BatchReadRequest{}},
		{"remote_read", `{"alias":"dev","files":[{"path":"/srv/a"}],"path":"/srv/b","startLine":1,"endLine":2}`, &RemoteReadFileRequest{}},
		{"remote_run_command", `{"alias":"dev","command":"pwd","cwd":"/srv"}`, &RemoteRunCommandRequest{}},
	} {
		err, warnings := decodeToolArguments(tc.name, []byte(tc.args), tc.request)
		if err != nil || len(warnings) == 0 {
			t.Fatalf("%s: err=%v warnings=%v", tc.name, err, warnings)
		}
	}
	if err, _ := decodeToolArguments("read", []byte(`{"path":"a.txt"}`), &BatchReadRequest{}); toolErrorCode(err) != "E_BAD_ARGS" {
		t.Fatalf("old read form accepted: %v", err)
	}
}
