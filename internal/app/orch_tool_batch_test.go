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
	"sync/atomic"
	"testing"
	"time"

	openai "github.com/sashabaranov/go-openai"
)

func newToolCall(name, args string) openai.ToolCall {
	return openai.ToolCall{Function: openai.FunctionCall{Name: name, Arguments: args}}
}

// Calls of one response share a single pool: they all start before any of them
// can finish, and the arguments the model sent reach the executor unchanged.
func TestBatchRunsCallsConcurrentlyAndPreservesArguments(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	calls := []openai.ToolCall{
		newToolCall("command", `{"command":"install"}`),
		newToolCall("edit", `{"path":"a.txt"}`),
		newToolCall("wait", `{"seconds":1}`),
	}
	started := make(chan int, len(calls))
	release := make(chan struct{})
	done := make(chan struct{})
	results := make([]toolResult, len(calls))
	go func() {
		defer close(done)
		a := &App{}
		a.executeToolBatch(ctx, ConfigState{ToolConcurrency: 4}, calls, nil,
			func(_ context.Context, i int, call openai.ToolCall) toolResult {
				if call.Function.Arguments != calls[i].Function.Arguments {
					return toolErrorResult(fmt.Errorf("arguments were rewritten"))
				}
				started <- i
				select {
				case <-release:
				case <-ctx.Done():
					return toolErrorResult(ctx.Err())
				}
				return toolResult{OK: true}
			}, func(i int, _ openai.ToolCall, r toolResult, _ int64) { results[i] = r })
	}()
	// Every call must start before any can complete: this proves concurrency
	// without timing guesses, and a deadline makes a serial implementation fail.
	for range calls {
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal("calls of one response did not execute concurrently")
		}
	}
	close(release)
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("batch did not finish")
	}
	for _, result := range results {
		if !result.OK {
			t.Fatal(result.Error)
		}
	}
}

// A failing call must not stop its peers, including a peer still queued behind
// the concurrency limit, and each peer keeps its own result.
func TestBatchFailureDoesNotStopQueuedPeers(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	calls := []openai.ToolCall{newToolCall("command", `{}`), newToolCall("command", `{}`), newToolCall("service", `{}`)}
	started := make(chan int, len(calls))
	release := make(chan struct{})
	done := make(chan struct{})
	results := make([]toolResult, len(calls))
	go func() {
		defer close(done)
		a := &App{}
		a.executeToolBatch(ctx, ConfigState{ToolConcurrency: 2}, calls, nil,
			func(ctx context.Context, i int, _ openai.ToolCall) toolResult {
				started <- i
				select {
				case <-release:
				case <-ctx.Done():
					return toolErrorResult(ctx.Err())
				}
				if i == 0 {
					return toolErrorResult(fmt.Errorf("failed"))
				}
				return toolResult{OK: true, Data: CommandResult{ExitCode: i * 3, Output: "preserved"}}
			}, func(i int, _ openai.ToolCall, r toolResult, _ int64) { results[i] = r })
	}()
	for range 2 {
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal("calls did not start concurrently")
		}
	}
	close(release)
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("batch did not finish")
	}
	if results[0].OK {
		t.Fatalf("failing call reported success: %+v", results[0])
	}
	for _, i := range []int{1, 2} {
		data, ok := results[i].Data.(CommandResult)
		if !results[i].OK || !ok || data.ExitCode != i*3 || data.Output != "preserved" {
			t.Fatalf("peer %d lost its result: %+v", i, results[i])
		}
	}
}

func TestBatchRunsIdenticalCalls(t *testing.T) {
	calls := []openai.ToolCall{newToolCall("command", `{"command":"echo hello"}`), newToolCall("command", `{"command":"echo hello"}`)}
	var count atomic.Int32
	results := make([]toolResult, len(calls))
	(&App{}).executeToolBatch(t.Context(), ConfigState{ToolConcurrency: 2}, calls, detectToolBatchConflicts(ConfigState{}, calls),
		func(context.Context, int, openai.ToolCall) toolResult { count.Add(1); return toolResult{OK: true} },
		func(i int, _ openai.ToolCall, result toolResult, _ int64) { results[i] = result })
	if count.Load() != 2 || !results[0].OK || !results[1].OK {
		t.Fatalf("both calls must run: count=%d results=%+v", count.Load(), results)
	}
}

func TestBatchRetainsExclusiveConflict(t *testing.T) {
	calls := []openai.ToolCall{newToolCall("ask", `{}`), newToolCall("command", `{"command":"true"}`)}
	conflicts := detectToolBatchConflicts(ConfigState{}, calls)
	results := make([]toolResult, len(calls))
	a := &App{}
	a.executeToolBatch(context.Background(), ConfigState{}, calls, conflicts,
		func(context.Context, int, openai.ToolCall) toolResult {
			t.Error("exclusive batch executed")
			return toolResult{OK: true}
		},
		func(i int, _ openai.ToolCall, r toolResult, _ int64) { results[i] = r })
	for _, result := range results {
		if result.ErrorCode != "E_ASK_BATCH_CONFLICT" {
			t.Fatalf("specific conflict overwritten: %+v", result)
		}
	}
}

func TestBatchCancellationDoesNotStartTools(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var published atomic.Int32
	a := &App{}
	a.executeToolBatch(ctx, ConfigState{}, []openai.ToolCall{newToolCall("command", `{}`)}, nil,
		func(context.Context, int, openai.ToolCall) toolResult {
			t.Error("cancelled batch started a tool")
			return toolResult{}
		}, func(i int, _ openai.ToolCall, r toolResult, _ int64) {
			published.Add(1)
			if i != 0 || r.OK || r.ErrorCode != "E_CANCELLED" {
				t.Errorf("unexpected cancellation at %d: %+v", i, r)
			}
		})
	if got := published.Load(); got != 1 {
		t.Fatalf("published %d cancellation results, want 1", got)
	}
}

func TestBatchPublishesFileFailureBeforePeerFinishes(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	calls := []openai.ToolCall{
		newToolCall("create", `{"path":"failed.txt"}`),
		newToolCall("command", `{}`),
	}
	failed := make(chan struct{})
	releasePeer := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		a := &App{}
		a.executeToolBatch(ctx, ConfigState{ToolConcurrency: 2}, calls, nil,
			func(ctx context.Context, i int, _ openai.ToolCall) toolResult {
				if i == 0 {
					return toolErrorResult(fmt.Errorf("write failed"))
				}
				select {
				case <-releasePeer:
				case <-ctx.Done():
				}
				return toolResult{OK: true}
			}, func(i int, _ openai.ToolCall, _ toolResult, _ int64) {
				if i == 0 {
					close(failed)
				}
			})
	}()
	select {
	case <-failed:
	case <-ctx.Done():
		t.Fatal("file failure waited for its peer")
	}
	close(releasePeer)
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("peer did not finish")
	}
}

func TestBatchPublishesValidatedEditBeforePeerFinishes(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cfg := ConfigState{Workspace: t.TempDir(), ToolConcurrency: 2, AutoValidationJSON: boolPtr(true)}
	writeTestFile(t, cfg.Workspace, "a.json", `{"status":"old"}`)
	calls := []openai.ToolCall{
		newToolCall("edit", `{"path":"a.json","changes":[{"oldText":"old","newText":"new"}]}`),
		newToolCall("remote_run_command", `{}`),
	}
	started, release := make(chan struct{}), make(chan struct{})
	published, done := make(chan toolResult, 1), make(chan struct{})
	a := newIsolatedTestApp(t)
	go func() {
		defer close(done)
		a.executeToolBatch(ctx, cfg, calls, nil, func(ctx context.Context, i int, call openai.ToolCall) toolResult {
			if i == 1 {
				close(started)
				select {
				case <-release:
				case <-ctx.Done():
				}
				return toolResult{OK: true}
			}
			<-started
			return a.executeTool(ctx, cfg, "batch", call.Function.Name, []byte(call.Function.Arguments))
		}, func(i int, _ openai.ToolCall, result toolResult, _ int64) {
			if i == 0 {
				published <- result
			}
		})
	}()
	select {
	case result := <-published:
		var edited MultiEditResult
		if !result.OK || !decodeToolData(result.Data, &edited) || edited.Validation == "" {
			t.Fatalf("edit must include its validation: %+v", result)
		}
	case <-ctx.Done():
		t.Fatal("validated edit waited for its peer")
	}
	close(release)
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("batch did not finish")
	}
}

func TestBatchLocalWriteConflicts(t *testing.T) {
	root := t.TempDir()
	call := func(path string) openai.ToolCall {
		args, _ := json.Marshal(map[string]any{"path": path, "content": "x"})
		return newToolCall("create", string(args))
	}
	if conflicts := detectToolBatchConflicts(ConfigState{Workspace: root}, []openai.ToolCall{call("a.txt"), call("b.txt")}); len(conflicts) != 0 {
		t.Fatalf("different paths must not conflict: %v", conflicts)
	}
	if conflicts := detectToolBatchConflicts(ConfigState{Workspace: root}, []openai.ToolCall{call("config.txt"), call("config.txt")}); toolErrorCode(conflicts[1]) != "E_WRITE_BATCH_CONFLICT" {
		t.Fatalf("same-path writes must conflict: %v", conflicts)
	}
	fetch := newToolCall("fetch", `{"url":"https://example.com","saveTo":"config.txt"}`)
	if conflicts := detectToolBatchConflicts(ConfigState{Workspace: root}, []openai.ToolCall{call("config.txt"), fetch}); toolErrorCode(conflicts[1]) != "E_WRITE_BATCH_CONFLICT" {
		t.Fatalf("saving a download must conflict with another write to the same path: %v", conflicts)
	}
}

// A failing HTTP status keeps its response details and never stops a peer.
func TestBatchKeepsHTTPResponseDetails(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusInternalServerError} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(status)
				fmt.Fprint(w, "response detail")
			}))
			defer server.Close()
			a := newIsolatedToolTestApp(t)
			args, _ := json.Marshal(HTTPRequestToolRequest{Method: "GET", URL: server.URL})
			calls := []openai.ToolCall{newToolCall("fetch", string(args)), newToolCall("command", `{"command":"true"}`)}
			results := make([]toolResult, 2)
			peerRan := false
			a.executeToolBatch(t.Context(), a.config, calls, nil,
				func(ctx context.Context, i int, call openai.ToolCall) toolResult {
					if i == 1 {
						peerRan = true
						return toolResult{OK: true}
					}
					return a.executeTool(ctx, a.config, "http-batch", call.Function.Name, []byte(call.Function.Arguments))
				}, func(i int, _ openai.ToolCall, result toolResult, _ int64) { results[i] = result })
			response, ok := results[0].Data.(HTTPRequestToolResult)
			if !results[0].OK || !ok || response.Status != status || response.Body != "response detail" {
				t.Fatalf("HTTP response details lost: %+v", results[0])
			}
			if !peerRan || !results[1].OK {
				t.Fatalf("a failing HTTP status must not stop its peer: %+v", results[1])
			}
		})
	}
}

// An incomplete transfer keeps its per-file details and never stops a peer.
func TestBatchKeepsIncompleteTransferDetails(t *testing.T) {
	for _, transfer := range []RemoteTransferResult{{FailedCount: 1}, {SkippedCount: 1}, {FileCount: 1}} {
		a := &App{}
		calls := []openai.ToolCall{newToolCall("remote_transfer", `{}`), newToolCall("read", `{"files":[{"path":"a.txt"}]}`)}
		results := make([]toolResult, len(calls))
		a.executeToolBatch(t.Context(), ConfigState{Workspace: t.TempDir()}, calls, nil,
			func(_ context.Context, index int, _ openai.ToolCall) toolResult {
				if index == 0 {
					return toolResult{OK: true, Data: transfer}
				}
				return toolResult{OK: true}
			}, func(index int, _ openai.ToolCall, result toolResult, _ int64) { results[index] = result },
		)
		if !results[0].OK || !reflect.DeepEqual(results[0].Data, transfer) {
			t.Fatalf("lost transfer details: %+v", results[0])
		}
		if !results[1].OK {
			t.Fatalf("an incomplete transfer must not stop its peer: %+v", results[1])
		}
	}
}

// The real loops must keep every peer of a failing call: one batch, one round.
func TestAgentLoopsKeepPeersWhenACallFails(t *testing.T) {
	for _, child := range []bool{false, true} {
		t.Run(fmt.Sprintf("child=%v", child), func(t *testing.T) {
			redirectAppStateDir(t)
			workspace := t.TempDir()
			reply := sseChatToolCallChunk("kept", "create", `{"path":"kept.txt","content":"kept","overwrite":false}`) +
				sseChatToolCallChunk("failed", "calculate", `{"expression":"1+"}`) +
				sseChatToolCallChunk("second", "create", `{"path":"second.txt","content":"second","overwrite":false}`) +
				sseChatFinishChunk("tool_calls") + sseDone
			harness := newSubagentReportHarness(t, reply, subagentTextReply("Finished."))
			a := NewApp()
			a.initialized, a.stats = true, nil
			cfg := subagentReportBaseConfig(harness.server.URL, workspace)
			if child {
				_, err := a.executeDelegate(context.Background(), cfg, "batch-child", AgentDelegateRequest{
					Task: "exercise one batch", MaxSteps: 3,
					tools: []openai.Tool{subagentReportTool("create"), subagentReportTool("calculate")},
				})
				if err != nil {
					t.Fatal(err)
				}
			} else {
				recorder := &batchOrderRecorder{done: make(chan struct{}, 1)}
				a.events = recorder
				if _, err := a.StartChat(ChatRequest{SessionID: "batch-main", Message: "exercise one batch", Config: cfg}); err != nil {
					t.Fatal(err)
				}
				select {
				case <-recorder.done:
				case <-time.After(15 * time.Second):
					t.Fatal("run did not finish")
				}
			}
			for name, want := range map[string]string{"kept.txt": "kept", "second.txt": "second"} {
				if content, err := os.ReadFile(filepath.Join(workspace, name)); err != nil || string(content) != want {
					t.Fatalf("peer write was lost: %s = %q, %v", name, content, err)
				}
			}
			requests := harness.recorded()
			if len(requests) != 2 {
				t.Fatalf("unexpected model rounds: %d", len(requests))
			}
			var tools int
			for _, message := range requests[1].Messages {
				if message.Role == "tool" {
					tools++
				}
			}
			if tools != 3 {
				t.Fatalf("missing tool results: %+v", requests[1].Messages)
			}
		})
	}
}

func TestBatchUsesDeclaredMutationPaths(t *testing.T) {
	cfg := ConfigState{Workspace: t.TempDir()}
	first := newToolCall("create", `{"path":"actual.txt","Path":"ignored.txt","content":"x"}`)
	actual := newToolCall("create", `{"path":"actual.txt","content":"y"}`)
	ignored := newToolCall("create", `{"path":"ignored.txt","content":"z"}`)
	var req CreateFileRequest
	if err, warnings := decodeToolArguments("create", []byte(first.Function.Arguments), &req); err != nil || len(warnings) != 1 || req.Path != "actual.txt" {
		t.Fatalf("execution contract: %+v %v %v", req, err, warnings)
	}
	calls := []openai.ToolCall{first, actual, ignored}
	conflicts := detectToolBatchConflicts(cfg, calls)
	if len(conflicts) != 1 || toolErrorCode(conflicts[1]) != "E_WRITE_BATCH_CONFLICT" {
		t.Errorf("only the declared path must conflict: %v", conflicts)
	}

}

// Exercise the actual main-run event publisher and real tool handlers rather
// than injecting result events into the desktop. A gated command cannot finish
// before its release file exists; both unrelated receipts must reach the
// native sink while the batch is still blocked.
func TestMainToolBatchPublishesResultsBeforeSlowPeer(t *testing.T) {
	a := newIsolatedToolTestApp(t)
	cfg := a.config
	cfg.ToolConcurrency = 3
	command := "echo ready > ready.txt; while [ ! -f release.txt ]; do sleep 0.02; done; echo slow-finished"
	if commandShell(command, cfg.GitBashPath).name == "powershell" {
		command = "echo ready > ready.txt; while (-not (Test-Path -LiteralPath 'release.txt')) { Start-Sleep -Milliseconds 20 }; echo slow-finished"
	}
	args, _ := json.Marshal(map[string]any{"command": command, "timeout": 8, "purpose": "Gate slow command"})
	calls := []openai.ToolCall{
		newToolCall("command", string(args)),
		newToolCall("calculate", `{"expression":"6*7","purpose":"Fast success"}`),
		newToolCall("calculate", `{"expression":"(","purpose":"Fast failure"}`),
	}
	for i, id := range []string{"slow", "fast", "failed"} {
		calls[i].ID = id
	}
	type event struct {
		name    string
		payload map[string]any
	}
	events := make(chan event, 16)
	a.events = nativeEventSink{send: func(name string, p any) {
		switch name {
		case "tool:execute", "tool:result", "tool:error":
			events <- event{name, p.(map[string]any)}
		}
	}}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	done := make(chan []toolOutcome, 1)
	go func() { done <- a.executeMainToolBatch(ctx, cfg, "run", "session", "batch", calls) }()
	started := map[string]bool{}
	completed := map[string]bool{}
	for !completed["fast"] || !completed["failed"] || !started["slow"] {
		select {
		case e := <-events:
			id := e.payload["toolCallId"].(string)
			if e.payload["toolBatchId"] != "batch" {
				t.Fatalf("wrong batch: %+v", e)
			}
			if e.name == "tool:execute" {
				started[id] = true
				continue
			}
			if id == "slow" {
				t.Fatal("slow command finished before being released")
			}
			if !started[id] {
				t.Fatalf("receipt before execution: %+v", e)
			}
			if (id == "fast" && e.name != "tool:result") || (id == "failed" && e.name != "tool:error") {
				t.Fatalf("wrong receipt: %+v", e)
			}
			completed[id] = true
		case <-done:
			t.Fatal("batch returned before gated command released")
		case <-ctx.Done():
			t.Fatal("fast tool results were blocked by their slow peer")
		}
	}
	// The two fast calls have already published even though the command
	// still owns its worker slot and cannot exit.
	if err := os.WriteFile(filepath.Join(cfg.Workspace, "release.txt"), []byte("go"), 0600); err != nil {
		t.Fatal(err)
	}
	select {
	case outcomes := <-done:
		if len(outcomes) != 3 || outcomes[0].callID != "slow" || !outcomes[0].result.OK || !outcomes[1].result.OK || outcomes[2].result.OK {
			t.Fatalf("model-facing call order or outcomes changed: %+v", outcomes)
		}
	case <-ctx.Done():
		t.Fatal("command did not finish after release")
	}
}
