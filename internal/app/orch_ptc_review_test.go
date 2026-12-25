// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"ally-dev/internal/tools/schemautil"
	openai "github.com/sashabaranov/go-openai"
)

func TestPTCRejectsAStaleCellBeforeExecuting(t *testing.T) {
	a := NewApp()
	if err := a.PTCAvailable(); err != nil {
		t.Skip(err)
	}
	defer stopPTCTestWorkers(t, a)
	cfg := ConfigState{Workspace: t.TempDir()}
	ctx := ptcTestContext(t.Context())
	id := "stale-cell"
	fresh, reset := a.ptcRequestContext(ctx, id, cfg.Workspace)
	if !reset {
		t.Fatal("fresh state missing notice")
	}
	ptcTestRun(t, a, fresh, cfg, id, "x=41")
	previous, reset := a.ptcRequestContext(ctx, id, cfg.Workspace)
	if reset {
		t.Fatal("live worker incorrectly reset")
	}
	a.dropPTC(id)
	payload, _ := json.Marshal(map[string]string{"code": "tools.create(path='unexpected.txt',content='bad')", "description": "stale script"})
	r := a.execPTC(previous, cfg, id, payload)
	if r.OK || r.ErrorCode != "E_PTC_STATE_RESET" {
		t.Fatalf("stale program not rejected: %+v", r)
	}
	if _, err := os.Stat(filepath.Join(cfg.Workspace, "unexpected.txt")); !os.IsNotExist(err) {
		t.Fatalf("stale program acted: %v", err)
	}
	fresh, reset = a.ptcRequestContext(ctx, id, cfg.Workspace)
	if !reset {
		t.Fatal("fresh notice after reset missing")
	}
	if got := ptcTestRun(t, a, fresh, cfg, id, "print('x' in globals())"); got.Output != "False\n" || !got.StateReset {
		t.Fatalf("fresh state: %+v", got)
	}
}

func TestPTCNestedReadImageIsAttachedNotSerialized(t *testing.T) {
	a := NewApp()
	if err := a.PTCAvailable(); err != nil {
		t.Skip(err)
	}
	defer stopPTCTestWorkers(t, a)
	cfg := ConfigState{Workspace: t.TempDir()}
	if err := os.WriteFile(filepath.Join(cfg.Workspace, "image.png"), []byte("\x89PNG\r\n\x1a\nmock"), 0600); err != nil {
		t.Fatal(err)
	}
	r := ptcTestRun(t, a, ptcTestContext(t.Context()), cfg, "image-cell", `r=tools.read(files=[{"path":"image.png"}]); print(r["data"]["files"][0]["kind"]); print("dataUrl" in r["data"]["files"][0])`)
	if r.Output != "image\nFalse\n" || len(r.Images) != 1 {
		t.Fatalf("image loss: %+v", r)
	}
	outer := finishToolResult(toolResult{OK: true, Data: r})
	images := collectReadImages(ptcToolName, &outer)
	if msg := readImageInjectionMessage(images); msg == nil || len(msg.MultiContent) != 2 {
		t.Fatalf("no provider image context: %v", msg)
	}
	raw, _ := json.Marshal(outer)
	if strings.Contains(string(raw), "data:image/png") {
		t.Fatal("base64 leaked into JSON result")
	}
}

func TestPTCParallelLanesAndOrderedMutation(t *testing.T) {
	call := func(name, args string) openai.ToolCall {
		return openai.ToolCall{Function: openai.FunctionCall{Name: name, Arguments: args}}
	}
	calls := []openai.ToolCall{call("read", "{}"), call("command", `{"command":"git status --short"}`), call("command", `{"command":"git status; echo x"}`), call("edit", "{}"), call("calculate", "{}"), call("ToolSearch", "{}"), call("ToolExec", "{}")}
	if got := ptcBatchLanes(calls); !reflect.DeepEqual(got, [][2]int{{0, 2}, {2, 3}, {3, 4}, {4, 6}, {6, 7}}) {
		t.Fatalf("bad lanes: %v", got)
	}
	a := NewApp()
	if err := a.PTCAvailable(); err != nil {
		t.Skip(err)
	}
	defer stopPTCTestWorkers(t, a)
	cfg := ConfigState{Workspace: t.TempDir(), ToolConcurrency: 4}
	r := ptcTestRun(t, a, ptcTestContext(t.Context()), cfg, "ordered", `a,b=tools.parallel([('create',{'path':'ordered.txt','content':'ready'}),('read',{'files':[{'path':'ordered.txt'}]})]); print(a['outcome'],b['outcome']); print(b['data']['files'][0]['content'])`)
	if !strings.Contains(r.Output, "ready") || r.ParallelBatches != 0 || r.toolOutcome() != toolSucceeded {
		t.Fatalf("write and dependent read overlapped: %+v", r)
	}
	if len(r.Calls) != 2 || !strings.Contains(r.Calls[0].Args, "ordered.txt") || strings.Contains(r.Calls[0].Args, "ready") {
		t.Fatalf("bad redacted receipt: %+v", r.Calls)
	}
}

func TestPTCLosslessArgumentsAndRedaction(t *testing.T) {
	w := &ptcWorker{out: bufio.NewScanner(strings.NewReader(`{"type":"tools","calls":[{"name":"ToolExec","args":{"id":9007199254740993,"password":"secret-password","headers":{"Authorization":"secret-token"},"files":[{"path":"a.go","content":"secret-source"}]}}]}`))}
	var msg ptcMessage
	if err := w.receive(&msg); err != nil {
		t.Fatal(err)
	}
	raw := string(msg.Calls[0].Args)
	if !strings.Contains(raw, "9007199254740993") {
		t.Fatalf("integer precision lost: %s", raw)
	}
	observed := ptcObservedArgs(raw)
	if !strings.Contains(observed, "9007199254740993") || !strings.Contains(observed, "a.go") || strings.Contains(observed, "secret-") {
		t.Fatalf("unsafe/lossy receipt: %s", observed)
	}
}

func TestPTCAggregateFailureAndDeadlines(t *testing.T) {
	a := NewApp()
	ctx := ptcTestContext(t.Context())
	cfg := ConfigState{Workspace: t.TempDir()}
	for _, timeout := range []int64{0, -1, 600001} {
		args, _ := json.Marshal(map[string]any{"timeoutMs": timeout, "code": "print(1)", "description": "test"})
		if r := a.execPTC(ctx, cfg, "timeout", args); r.OK || r.ErrorCode != "E_BAD_ARGS" {
			t.Fatalf("bad deadline accepted: %+v", r)
		}
	}
	if err := a.PTCAvailable(); err != nil {
		t.Skip(err)
	}
	defer stopPTCTestWorkers(t, a)
	r := ptcTestRun(t, a, ctx, cfg, "failure", `ok=tools.calculate(expression="1+1"); bad=tools.call("not_available",{}); print(ok["outcome"],bad["outcome"])`)
	if r.Interpreter != toolSucceeded || r.toolOutcome() != toolPartial || len(r.Calls) != 2 || r.Calls[1].ErrorCode != "E_TOOL_DISABLED" {
		t.Fatalf("nested failure hidden: %+v", r)
	}
	outer := finishToolResult(toolResult{OK: true, Data: r})
	text := compactToolResultForModel(ptcToolName, outer, "")
	if !strings.Contains(text, "interpreter=succeeded") || !strings.Contains(text, "Call 2 not_available: failed E_TOOL_DISABLED") {
		t.Fatalf("failure summary missing: %s", text)
	}
	if got := (ptcResult{Interpreter: toolCancelled, Calls: []ptcReceipt{{Outcome: toolUnknown}}}).toolOutcome(); got != toolUnknown {
		t.Fatal("unknown effect hidden by cancellation")
	}
	r = ptcTestRun(t, a, ctx, cfg, "native-fd", `import os; os.write(1,b"not a protocol frame\n"); print("valid output")`)
	if r.Output != "valid output\n" || r.toolOutcome() != toolSucceeded {
		t.Fatalf("native stdout corrupted protocol: %+v", r)
	}
}

func TestPTCPurposeAndOutputSchema(t *testing.T) {
	direct, ctx := ptcPresentation(t.Context(), chatTools(), true)
	if toolPurposeFields(ctx)[ptcToolName] != "description" {
		t.Fatal("run_code description not mapped as purpose")
	}
	for _, tool := range direct {
		if tool.Function.Name == ptcToolName {
			if schemautil.Map(tool.Function.Parameters)[schemautil.PurposeFieldKey] != nil {
				t.Fatal("host purpose metadata leaked into schema")
			}
		}
	}
	for _, tool := range chatTools() {
		if tool.Function.Name == "read" && ptcToolDefinition(tool.Function).Result == "" {
			t.Fatal("read shape missing")
		}
	}
}

func TestPTCRejectsConcurrentSDKButRetainsBoundMethods(t *testing.T) {
	a := NewApp()
	if err := a.PTCAvailable(); err != nil {
		t.Skip(err)
	}
	defer stopPTCTestWorkers(t, a)
	cfg := ConfigState{Workspace: t.TempDir()}
	ctx := ptcTestContext(t.Context())
	id := "threaded"
	r := ptcTestRun(t, a, ctx, cfg, id, `import threading
old_tools=tools
calc=tools.calculate
failures=[]
def worker():
    try: tools.calculate(expression="1+1")
    except RuntimeError as exc: failures.append(str(exc))
t=threading.Thread(target=worker); t.start(); t.join()
print(len(failures),tools.calculate(expression="1+1")["data"]["value"])`)
	if r.Output != "1 2\n" || len(r.Calls) != 1 {
		t.Fatalf("concurrent SDK call interleaved: %+v", r)
	}
	r = ptcTestRun(t, a, ctx, cfg, id, `print(old_tools.describe("calculate")[0]["name"])
print(calc(expression="0")["data"].get("value",0))`)
	if r.Output != "calculate\n0\n" || len(r.Calls) != 1 || r.SchemaLookups != 1 {
		t.Fatalf("persistent bound SDK method lost: %+v", r)
	}
}

// Cancellation while the model is thinking happens outside execPTC, so
// previous successful cells must not leave a live namespace for the next run.
func TestFinishCancelledRunResetsIdlePTC(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	if err := a.PTCAvailable(); err != nil {
		t.Skip(err)
	}
	defer stopPTCTestWorkers(t, a)
	const id, run = "cancelled-ptc", "cancelled-between-cells"
	cfg := ConfigState{Workspace: t.TempDir()}
	ctx := ptcTestContext(t.Context())
	ptcTestRun(t, a, ctx, cfg, id, "x=41")
	if _, fresh := a.ptcRequestContext(ctx, id, cfg.Workspace); fresh {
		t.Fatal("successful cell did not retain state")
	}
	// Successful run teardown also cancels its delegate context; it must
	// preserve the namespace even though that context is now cancelled.
	registerApiRun(t, a, "completed-ptc", id)
	completeCtx, stopDelegates := context.WithCancel(t.Context())
	stopDelegates()
	a.finishRun(runFinish{ctx: completeCtx, sessionID: id, runID: "completed-ptc", workspace: cfg.Workspace, started: time.Now()}, nil, runOutcome{kind: "done"})
	if got := ptcTestRun(t, a, ctx, cfg, id, "print(x)"); got.StateReset || got.Output != "41\n" {
		t.Fatalf("successful run reset namespace: %+v", got)
	}
	registerApiRun(t, a, run, id)
	a.finishRun(runFinish{ctx: t.Context(), sessionID: id, runID: run, workspace: cfg.Workspace, started: time.Now()}, nil, runOutcome{kind: "cancelled", message: "cancelled"})
	next, fresh := a.ptcRequestContext(ctx, id, cfg.Workspace)
	if !fresh {
		t.Fatal("cancelled run retained idle interpreter")
	}
	if got := ptcTestRun(t, a, next, cfg, id, "print('x' in globals())"); !got.StateReset || got.Output != "False\n" {
		t.Fatalf("next run inherited cancelled state: %+v", got)
	}
}
