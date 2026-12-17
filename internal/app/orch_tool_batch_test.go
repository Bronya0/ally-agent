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

func TestBatchDuplicateNoticeDoesNotMaskOriginalOutcome(t *testing.T) {
	for _, originalFails := range []bool{false, true} {
		t.Run(fmt.Sprintf("originalFails=%v", originalFails), func(t *testing.T) {
			calls := []openai.ToolCall{
				newToolCall("calculate", `{"expression":"1+1"}`),
				newToolCall("calculate", `{"expression":"1+1"}`),
				newToolCall("command", `{"command":"true"}`),
			}
			conflicts := detectToolBatchConflicts(ConfigState{}, calls)
			if toolErrorCode(conflicts[1]) != "E_DUPLICATE_TOOL_CALL" {
				t.Fatalf("expected duplicate: %v", conflicts)
			}
			results := make([]toolResult, len(calls))
			a := &App{}
			a.executeToolBatch(context.Background(), ConfigState{}, calls, conflicts,
				func(_ context.Context, i int, _ openai.ToolCall) toolResult {
					if i == 1 {
						t.Error("duplicate executed")
					}
					return toolResult{OK: !(i == 0 && originalFails)}
				}, func(i int, _ openai.ToolCall, r toolResult, _ int64) { results[i] = r })
			if results[0].OK == originalFails || results[1].ErrorCode != "E_DUPLICATE_TOOL_CALL" || !results[2].OK {
				t.Fatalf("duplicate changed the outcome of its peers: %+v", results)
			}
		})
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
	var count atomic.Int32
	a := &App{}
	a.executeToolBatch(ctx, ConfigState{}, []openai.ToolCall{newToolCall("command", `{}`)}, nil,
		func(context.Context, int, openai.ToolCall) toolResult { count.Add(1); return toolResult{OK: true} },
		func(_ int, _ openai.ToolCall, r toolResult, _ int64) {
			if r.ErrorCode != "E_CANCELLED" {
				t.Errorf("unexpected cancellation: %+v", r)
			}
		})
	if count.Load() != 0 {
		t.Fatal("cancelled batch started a tool")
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
					Task: "exercise one batch", CleanContext: true, MaxSteps: 3,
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

// The executor accepts common relay encodings of arrays. Planning must see
// exactly those writes too, without rewriting the call stored for replay.
func TestBatchRecognizesRepairedWrites(t *testing.T) {
	cfg := ConfigState{Workspace: t.TempDir()}
	local := newToolCall("create", `{"path":"a.txt","content":"x"}`)
	remote := newToolCall("remote_create_file", `{"alias":"dev","path":"/tmp/a.txt","content":"x"}`)
	for _, tc := range []struct {
		first, second openai.ToolCall
		target        any
	}{
		{newToolCall("edit", `{"path":"a.txt","changes":{"oldText":"x","newText":"y"}}`), local, &FileTextEdits{}},
		{newToolCall("delete", `{"paths":"[\"a.txt\"]"}`), local, &DeletePathRequest{}},
		{newToolCall("remote_delete_path", `{"alias":"dev","paths":"[\"/tmp/a.txt\"]"}`), remote, &RemoteDeletePathRequest{}},
		{newToolCall("remote_transfer", `{"alias":"dev","action":"download","files":{"localPath":"a.txt","remotePath":"/tmp/a.txt"}}`), local, &RemoteTransferRequest{}},
	} {
		t.Run(tc.first.Function.Name, func(t *testing.T) {
			if err, warnings := decodeToolArguments(tc.first.Function.Name, []byte(tc.first.Function.Arguments), tc.target); err != nil || len(warnings) == 0 {
				t.Fatalf("expected repairable call, got %v, %v", err, warnings)
			}
			conflicts := detectToolBatchConflicts(cfg, []openai.ToolCall{tc.first, tc.second})
			if len(conflicts) != 1 || toolErrorCode(conflicts[1]) != "E_WRITE_BATCH_CONFLICT" {
				t.Fatalf("repaired write did not own its target: %v", conflicts)
			}
		})
	}
	plan := newToolCall("plan", `{"steps":"[\"Read\",\"Test\"]"}`)
	if result := newIsolatedTestApp(t).executeTool(t.Context(), cfg, "plan-repair", "plan", []byte(plan.Function.Arguments)); !result.OK {
		t.Fatalf("plan was not repairable: %+v", result)
	}
	for _, tc := range []struct {
		steps string
		want  string
	}{
		{plan.Function.Arguments, "E_PLAN_BATCH_CONFLICT"},
		{`{"steps":"not an array"}`, ""},
	} {
		conflicts := detectToolBatchConflicts(cfg, []openai.ToolCall{newToolCall("plan", tc.steps), newToolCall("plan", `{"finish":"Read"}`)})
		if code := toolErrorCode(conflicts[1]); code != tc.want {
			t.Fatalf("plan %s: unexpected conflicts %v", tc.steps, conflicts)
		}
	}
}

func TestBatchTracksRepairedEditAfterExecution(t *testing.T) {
	cfg := ConfigState{Workspace: t.TempDir(), AutoValidationJSON: boolPtr(true)}
	a := newIsolatedTestApp(t)
	writeToolTestFile(t, cfg.Workspace, "a.json", `{"status":"old"}`)
	call := newToolCall("edit", `{"path":"a.json","changes":"[{\"oldText\":\"old\",\"newText\":\"new\"}]"}`)
	var result toolResult
	a.executeToolBatch(t.Context(), cfg, []openai.ToolCall{call}, nil,
		func(ctx context.Context, _ int, c openai.ToolCall) toolResult {
			return a.executeTool(ctx, cfg, "edit-repair", c.Function.Name, []byte(c.Function.Arguments))
		}, func(_ int, _ openai.ToolCall, r toolResult, _ int64) { result = r })
	var edited MultiEditResult
	if !result.OK || !decodeToolData(result.Data, &edited) || edited.Validation == "" {
		t.Errorf("repaired edit must report the batch validation: %+v", result)
	}
	var reads, edits []string
	trackFileFromToolResult(call.Function.Name, call.Function.Arguments, &result, &reads, &edits, map[string]bool{}, map[string]bool{})
	if !reflect.DeepEqual(edits, []string{"a.json"}) {
		t.Errorf("edited file missing from subagent report: %v", edits)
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
	if paths := localMutationPathsForValidation(first); !reflect.DeepEqual(paths, []string{"actual.txt"}) {
		t.Errorf("validation uses undeclared path: %v", paths)
	}
	var reads, edits []string
	trackFileFromToolResult(first.Function.Name, first.Function.Arguments, &toolResult{OK: true},
		&reads, &edits, map[string]bool{}, map[string]bool{})
	if !reflect.DeepEqual(edits, []string{"actual.txt"}) {
		t.Errorf("subagent report uses undeclared path: %v", edits)
	}
}
