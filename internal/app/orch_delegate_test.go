// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func requestHasMessage(req subagentReportRequest, role, text string) bool {
	for _, m := range req.Messages {
		if m.Role == role && strings.Contains(m.Content, text) {
			return true
		}
	}
	return false
}

func awaitChildTest[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(4 * time.Second):
		t.Fatal("no child/parent event")
		panic("unreachable")
	}
}

// Both child providers are held open. The parent still answers a user
// follow-up. Cancelling A preserves its work without waking the model just
// for that report; the parent receives both reports after B settles.
func TestSubagentParallelChatAndTargetedCancellation(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	rec := &compactRecorder{done: make(chan struct{})}
	pause := make(chan map[string]any, 4)
	cancelled := make(chan struct{}, 1)
	a.events = nativeEventSink{send: func(name string, payload any) {
		rec.Emit(name, payload)
		if name == "run:waiting_children" {
			pause <- payload.(map[string]any)
		}
		if m, ok := payload.(map[string]any); name == "sub:error" && ok && m["status"] == "cancelled" {
			cancelled <- struct{}{}
		}
	}}
	waiting := make(chan string, 4)
	turns := make(chan string, 8)
	release := make(chan struct{}, 1)
	child := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req subagentReportRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		task := req.Messages[2].Content
		w.Header().Set("Content-Type", "text/event-stream")
		hasCommand := false
		for _, tool := range req.Tools {
			switch tool.Function.Name {
			case "command":
				hasCommand = true
			case "suggest", "plan", "subagent", "service", "scheduled_task":
				t.Errorf("unexpected child permission %s", tool.Function.Name)
			}
		}
		if !hasCommand {
			t.Error("child did not inherit the command tool")
		}
		if strings.Contains(task, "writer") {
			if !requestHasMessage(req, "tool", "") {
				fmt.Fprint(w, sseChatChunk("partial finding")+subagentToolCallReply("create", `{"path":"kept.txt","content":"made"}`))
				return
			}
			waiting <- "writer"
		} else {
			waiting <- "reader"
		}
		select {
		case <-r.Context().Done():
			return
		case <-release:
			fmt.Fprint(w, subagentTextReply("evidence B "+strings.Repeat("细", 600)))
		}
	}))
	defer child.Close()
	defer close(release)
	spawn := sseChatToolCallChunk("a", "subagent", `{"task":"writer","role":"writer","maxSteps":4}`) +
		sseChatToolCallChunk("b", "subagent", `{"task":"reader","role":"reader","maxSteps":3}`) + sseChatFinishChunk("tool_calls") + sseDone
	main := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req subagentReportRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		last := req.Messages[len(req.Messages)-1]
		if last.Content == "begin" {
			fmt.Fprint(w, spawn)
			return
		}
		turns <- last.Content
		fmt.Fprint(w, subagentTextReply("answer "+fmt.Sprint(len(req.Messages))))
	}))
	defer main.Close()
	cfg := subagentReportBaseConfig(main.URL, a.config.Workspace)
	model := ModelConfig{Model: "worker", ProviderName: "local", BaseURL: child.URL, APIKey: "test", APIFormat: apiFormatOpenAIChat}
	cfg.Models = []ModelConfig{model}
	id, err := a.StartChat(ChatRequest{SessionID: "parallel", Message: "begin", Config: cfg, SubagentModel: &SubagentModelSelection{Model: identityOfModel(model)}})
	if err != nil {
		t.Fatal(err)
	}
	defer a.CancelRun(id)
	first, second := awaitChildTest(t, waiting), awaitChildTest(t, waiting)
	if first == second {
		t.Fatal("two independent delegates did not run")
	}
	if got := awaitChildTest(t, turns); !strings.Contains(got, "queued") {
		t.Fatalf("missing spawn receipt: %q", got)
	}
	firstPause := awaitChildTest(t, pause)
	firstRequests, _ := firstPause["modelRequests"].(int)
	duration, hasDuration := firstPause["durationMs"].(int64)
	output, _ := firstPause["outputTokens"].(int)
	if _, err := time.Parse(time.RFC3339, fmt.Sprint(firstPause["completedAt"])); err != nil ||
		firstRequests < 2 || firstPause["steps"] != 2 || !hasDuration || duration < 0 || output <= 0 {
		t.Fatalf("wait event missing parent reply timing or usage: %#v", firstPause)
	}
	if err := a.InjectRunMessage(id, "still there?"); err != nil {
		t.Fatal(err)
	}
	if got := awaitChildTest(t, turns); got != "still there?" {
		t.Fatalf("parent did not take user input: %q", got)
	}
	next := awaitChildTest(t, pause)
	if requests, _ := next["modelRequests"].(int); requests <= firstRequests || next["steps"] != 3 {
		t.Fatalf("follow-up reply did not publish updated usage: %#v", next)
	}
	var writer, reader string
	for _, r := range a.GetSubagents() {
		if r.Role == "writer" {
			writer = r.ID
		} else {
			reader = r.ID
		}
	}
	if err := a.CancelSubagent("other", writer); err == nil {
		t.Fatal("cross-session cancellation accepted")
	}
	if err := a.CancelSubagent("parallel", writer); err != nil {
		t.Fatal(err)
	}
	awaitChildTest(t, cancelled)
	select {
	case got := <-turns:
		t.Fatalf("parent resumed for a single terminal report: %q", got)
	default:
	}
	status, err := a.controlDelegate("parallel", AgentDelegateRequest{Action: "status", ID: reader})
	if err != nil || status.Status != "running" {
		t.Fatalf("sibling stopped: %+v %v", status, err)
	}
	result, err := a.controlDelegate("parallel", AgentDelegateRequest{Action: "status", ID: writer})
	if err != nil || result.Status != "cancelled" {
		t.Fatalf("partial result lost: %+v %v", result, err)
	}
	if b, err := os.ReadFile(filepath.Join(cfg.Workspace, "kept.txt")); err != nil || string(b) != "made" {
		t.Fatalf("cancel rolled back the file: %q %v", b, err)
	}
	release <- struct{}{}
	if got := awaitChildTest(t, turns); !strings.Contains(got, reader+" \"completed") || !strings.Contains(got, writer+" \"cancelled") ||
		!strings.Contains(got, "partial finding") || strings.Count(got, "细") != 600 {
		t.Fatalf("expected both complete reports: %q", got)
	}
	awaitChildTest(t, rec.done)
	if rec.endStatus() != "run:done" || len(turns) != 0 || slotsInUse(a) != 0 {
		t.Fatalf("unexpected extra turns or slots: %v %d %d", rec.errorEvents(), len(turns), slotsInUse(a))
	}
}

func TestSubagentGuidanceSurvivesOverflowAndCannotReachRetiredChild(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	h := newSubagentReportHarness(t, subagentToolCallReply("read", `{"files":[{"path":"missing.txt"}]}`),
		overflowLengthError, subagentTextReply("checkpoint"),
		subagentToolCallReply("create", `{"path":"one.txt","content":"guided"}`), subagentTextReply("checked"))
	cfg := subagentReportBaseConfig(h.server.URL, a.config.Workspace)
	cfg.LLMRetries = 1
	g := newDelegateGroup()
	ctx, cancel := context.WithCancel(context.WithValue(t.Context(), delegateGroupKey{}, g))
	defer func() { cancel(); g.workers.Wait() }()
	var sent string
	a.events = nativeEventSink{send: func(name string, payload any) {
		event, ok := payload.(map[string]any)
		if !ok || name != "sub:tool:result" || event["name"] != "read" {
			return
		}
		sent = fmt.Sprintf(`{"action":"send","id":%q,"task":"use one.txt"}`, event["id"])
		if res := a.executeTool(ctx, cfg, "s", "subagent", []byte(sent)); !res.OK {
			t.Errorf("send: %+v", res)
		}
	}}
	req := AgentDelegateRequest{Task: "inspect the folder and create the requested file", Role: "writer", MaxSteps: 4}
	if _, err := a.executeDelegate(ctx, cfg, "s", req); err != nil {
		t.Fatal(err)
	}
	awaitChildTest(t, g.wake)
	g.workers.Wait()
	got := a.GetSubagents()[0]
	if got.Status != "completed" || got.Blocker != "" || len(got.Exchange) != 3 || !got.Exchange[0].Received || !got.Exchange[1].Received || got.Exchange[2].Received {
		t.Fatalf("bad receipt states: %+v", got)
	}
	requests := h.recorded()
	if len(requests) != 5 || !requestHasMessage(requests[1], "user", "use one.txt") ||
		requestHasMessage(requests[2], "user", "use one.txt") || !requestHasMessage(requests[3], "user", "use one.txt") ||
		!requestHasMessage(requests[4], "tool", "one.txt") {
		t.Fatal("guidance lost during overflow recovery or did not produce its file")
	}
	if contents, err := os.ReadFile(filepath.Join(cfg.Workspace, "one.txt")); err != nil || string(contents) != "guided" {
		t.Fatalf("guided write missing: %s, %v", contents, err)
	}
	if res := a.executeTool(ctx, cfg, "s", "subagent", []byte(sent)); res.OK {
		t.Fatal("retired child accepted an instruction")
	}
}

func TestSubagentFailedTurnRetainsWritesAndUnconfirmedInstruction(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	h := newSubagentReportHarness(t,
		sseChatChunk("one change")+subagentToolCallReply("create", `{"path":"kept.txt","content":"made"}`),
		subagentToolCallReply("ask", delegateTestAskRequest("q1", "Proceed?", "yes", "Continue", "no", "Stop")),
		sseChatChunk("invalid")+sseChatFinishChunk("content_filter")+sseDone)
	cfg := subagentReportBaseConfig(h.server.URL, a.config.Workspace)
	g := newDelegateGroup()
	ctx, cancel := context.WithCancel(context.WithValue(t.Context(), delegateGroupKey{}, g))
	defer func() { cancel(); g.workers.Wait() }()
	r, err := a.executeDelegate(ctx, cfg, "s", AgentDelegateRequest{Task: "update", MaxSteps: 4})
	if err != nil {
		t.Fatal(err)
	}
	awaitChildTest(t, g.wake)
	question := a.takeDelegateUpdates(g)
	if len(question) != 1 || !isTranscriptContext(delegateUpdateMessage(question)) {
		t.Fatal("blocker counted as a user prompt")
	}
	if _, err := a.controlDelegate("s", AgentDelegateRequest{Action: "send", ID: r.AgentID, Task: delegateTestAnswer(question[0].askID, "verify")}); err != nil {
		t.Fatal(err)
	}
	awaitChildTest(t, g.wake)
	g.workers.Wait()
	got := a.GetSubagents()[0]
	if got.Status != "failed" || got.Summary != "one change" || got.Error == "" {
		t.Fatalf("lost partial work: %+v", got)
	}
	if len(got.Exchange) != 4 || got.Exchange[2].Kind != "answer" || got.Exchange[2].Received {
		t.Fatalf("rejected turn acknowledged a message: %+v", got.Exchange)
	}
}

func TestSubagentCancelWhileQueuedAndWaiting(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	h := newSubagentReportHarness(t, subagentToolCallReply("ask", delegateTestAskRequest("q1", "file?", "one", "first", "two", "second")))
	cfg := subagentReportBaseConfig(h.server.URL, a.config.Workspace)
	g := newDelegateGroup()
	ctx, cancel := context.WithCancel(context.WithValue(t.Context(), delegateGroupKey{}, g))
	defer func() { cancel(); g.workers.Wait() }()
	req := AgentDelegateRequest{Task: "inspect", MaxSteps: 3}
	first, err := a.executeDelegate(ctx, cfg, "s", req)
	if err != nil {
		t.Fatal(err)
	}
	awaitChildTest(t, g.wake)
	a.takeDelegateUpdates(g)
	if used := slotsInUse(a); used != 0 {
		t.Fatalf("waiting child held an execution slot: %d", used)
	}
	for range DefaultSubagentConcurrency {
		if err := a.acquireSubagentSlot(t.Context()); err != nil {
			t.Fatal(err)
		}
		defer a.releaseSubagentSlot()
	}
	second, err := a.executeDelegate(ctx, cfg, "s", req)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.CancelSubagent("s", second.AgentID); err != nil {
		t.Fatal(err)
	}
	awaitChildTest(t, g.wake)
	state, err := a.controlDelegate("s", AgentDelegateRequest{Action: "status", ID: first.AgentID})
	if err != nil || state.Status != "waiting" || state.Summary != "file?" {
		t.Fatalf("queued cancellation affected sibling: %+v %v", state, err)
	}
	cancel()
	g.workers.Wait()
	if len(h.recorded()) != 1 || slotsInUse(a) != DefaultSubagentConcurrency {
		t.Fatal("cancelled child started or released another owner's slot")
	}
	for _, r := range a.GetSubagents() {
		if r.Status != "cancelled" {
			t.Fatalf("orphaned child: %+v", r)
		}
	}
}

func TestSubagentWaitBatchesReportsAndWakesForInput(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	g := newDelegateGroup()
	a.runInputs["r"] = make(chan runInput, 1)
	a.delegateWakes["r"] = g.wake
	a.runSessions["r"] = "s"
	first := &SubagentRun{ID: "first", SessionID: "s", Status: "completed", control: &delegateControl{group: g}}
	first.notifyParent("report", "first result")
	first.control = nil
	second := &SubagentRun{ID: "second", SessionID: "s", Status: "running", control: &delegateControl{group: g}}
	a.subRuns[first.ID], a.subRuns[second.ID] = first, second
	var waits int
	a.events = nativeEventSink{send: func(name string, _ any) {
		if name != "run:waiting_children" {
			return
		}
		waits++
		if waits == 1 {
			if err := a.InjectRunMessage("r", "change direction"); err != nil {
				t.Fatal(err)
			}
		} else {
			a.subRunsMu.Lock()
			second.Status = "completed"
			second.notifyParent("report", "second result")
			second.control = nil
			a.subRunsMu.Unlock()
		}
	}}
	if !a.awaitDelegateUpdate(t.Context(), "r", g, time.Now(), 0) || waits != 1 || len(a.drainPendingInputs("r")) != 1 {
		t.Fatal("a partial report ended the wait, or injected input was lost")
	}
	if !a.awaitDelegateUpdate(t.Context(), "r", g, time.Now(), 0) || waits != 2 {
		t.Fatal("did not wait for the remaining required child")
	}
	if got := a.takeDelegateUpdates(g); len(got) != 2 || got[0].text != "first result" || got[1].text != "second result" {
		t.Fatalf("terminal reports were not batched: %+v", got)
	}
}

func TestSubagentWaitWakesForRequiredQuestion(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	g := newDelegateGroup()
	question := &SubagentRun{ID: "question", Status: "waiting", control: &delegateControl{group: g}}
	question.control.ask = &pendingDelegateAsk{id: "question.1", ctx: t.Context()}
	question.notifyParent("question", "which file?")
	running := &SubagentRun{ID: "runner", Status: "running", control: &delegateControl{group: g}}
	a.subRuns[question.ID], a.subRuns[running.ID] = question, running
	a.events = nativeEventSink{send: func(name string, _ any) {
		if name == "run:waiting_children" {
			t.Fatal("parked despite an unanswered question from a required child")
		}
	}}
	if !a.awaitDelegateUpdate(t.Context(), "r", g, time.Now(), 0) {
		t.Fatal("question did not request a parent turn")
	}
}

func TestSubagentWaitOnlyHoldsAnsweredBlocker(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	g := newDelegateGroup()
	r := &SubagentRun{ID: "worker", Status: "waiting", control: &delegateControl{group: g}}
	a.subRuns[r.ID] = r
	if a.awaitDelegateUpdate(t.Context(), "r", g, time.Now(), 0) {
		t.Fatal("previously delivered question without guidance held the parent open")
	}

	r.control.ask = &pendingDelegateAsk{done: true}
	announced := false
	a.events = nativeEventSink{send: func(name string, _ any) {
		if name != "run:waiting_children" {
			return
		}
		announced = true
		a.subRunsMu.Lock()
		r.Status = "completed"
		r.notifyParent("report", "checked the current file")
		r.control = nil
		a.subRunsMu.Unlock()
	}}
	if !a.awaitDelegateUpdate(t.Context(), "r", g, time.Now(), 0) || !announced {
		t.Fatal("a required child with queued guidance did not hold the parent open")
	}
}

func TestSubagentToolsFollowConfiguredPermissions(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	cfg := ConfigState{Workspace: t.TempDir()}
	tools := subagentTools(cfg, true)
	var fetchSchema any
	for _, tool := range a.buildToolsForConfig(cfg) {
		if tool.Function.Name == "fetch" {
			fetchSchema = tool.Function.Parameters
		}
	}
	for _, child := range tools {
		if child.Function.Name == "fetch" && !reflect.DeepEqual(fetchSchema, child.Function.Parameters) {
			t.Fatal("child fetch parameters differ from parent")
		}
	}
	ctx := withBuiltinToolAvailability(t.Context(), tools)
	for _, name := range []string{"read", "calculate", "command", "fetch", "toolsearch", "toolexec", "edit", "create", "delete", "remote_edit", "remote_transfer"} {
		if builtinToolDisabled(ctx, cfg, name) {
			t.Fatalf("default tool %s missing", name)
		}
	}
	for _, name := range []string{"subagent", "suggest", "plan", "service", "scheduled_task", "screenshot", "render_html"} {
		if !builtinToolDisabled(ctx, cfg, name) {
			t.Fatalf("unexpected default permission %s", name)
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, r.Method)
	}))
	defer server.Close()
	cfg.AllowPrivateNetwork = boolPtr(true)
	args := []byte(fmt.Sprintf(`{"purpose":"verify child request","url":%q,"method":"POST"}`, server.URL))
	got := a.executeTool(ctx, cfg, "s", "fetch", args)
	if response, ok := got.Data.(HTTPRequestToolResult); !got.OK || !ok || response.Body != "POST" {
		t.Fatalf("child fetch: %+v", got)
	}
	for _, retired := range []string{"list_files", "web_fetch", "batch_read", "replace_exact", "replace_lines", "bash", "glob", "list", "start_service", "stop_service", "list_services"} {
		result := a.executeTool(ctx, cfg, "s", retired, []byte("{}"))
		if result.OK || !strings.Contains(result.Error, "unknown tool") {
			t.Fatalf("%s still executes: %+v", retired, result)
		}
	}
	cfg.SubagentDisabledTools = []string{"fetch"}
	newChild := withBuiltinToolAvailability(t.Context(), subagentTools(cfg, true))
	if denied := a.executeTool(newChild, cfg, "s", "fetch", args); denied.ErrorCode != "E_TOOL_DISABLED" || builtinToolDisabled(ctx, cfg, "fetch") {
		t.Fatalf("child fetch disable did not respect snapshot: %+v", denied)
	}
	cfg.DisabledTools = []string{"fetch", "create", "read"}
	cfg.SubagentDisabledTools = []string{"command", "ToolExec"}
	ctx = withBuiltinToolAvailability(t.Context(), subagentTools(cfg, true))
	for _, name := range []string{"web_fetch", "list_files", "create", "read", "fetch", "toolexec", "toolsearch", "command"} {
		if !builtinToolDisabled(ctx, cfg, name) {
			t.Fatalf("unexpected %s", name)
		}
	}
}

func TestSubagentCommandUsesExistingCommandRuntime(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	h := newSubagentReportHarness(t,
		subagentToolCallReply("command", `{"command":"echo child-command-check","timeout":10}`),
		subagentTextReply("verified"))
	cfg := subagentReportBaseConfig(h.server.URL, a.config.Workspace)
	g := newDelegateGroup()
	ctx, cancel := context.WithCancel(context.WithValue(t.Context(), delegateGroupKey{}, g))
	defer func() { cancel(); g.workers.Wait() }()
	_, err := a.executeDelegate(ctx, cfg, "s", AgentDelegateRequest{Task: "confirm the command is executable", MaxSteps: 3})
	if err != nil {
		t.Fatal(err)
	}
	awaitChildTest(t, g.wake)
	g.workers.Wait()
	recorded := h.recorded()
	if len(recorded) != 2 || !requestHasMessage(recorded[1], "tool", "child-command-check") {
		t.Fatalf("child did not receive command output: %d requests", len(recorded))
	}
}

func TestCancelledChildDoesNotEnterAvailableSlot(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	a.events = nativeEventSink{send: func(name string, _ any) {
		t.Errorf("cancelled child emitted %s", name)
	}}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, status := range []string{"queued", "waiting"} {
		for range 32 {
			r := &SubagentRun{Status: status, control: &delegateControl{}}
			if err := a.startDelegateSlot(ctx, r); err != context.Canceled {
				t.Fatalf("start returned %v", err)
			}
			if r.Status != status || r.control.slot || slotsInUse(a) != 0 {
				t.Fatalf("cancelled child changed status or kept a slot: %+v", r)
			}
		}
	}
}
