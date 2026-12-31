// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	openai "github.com/sashabaranov/go-openai"
)

func (a *App) readFileWithConfig(cfg ConfigState, req ReadFileRequest) (ReadFileResult, error) {
	snapshot, err := a.loadReadFileSnapshot(cfg, req)
	if err != nil {
		return ReadFileResult{}, err
	}
	return snapshot(req)
}

func TestForegroundCommandTimeoutTerminatesWithoutService(t *testing.T) {
	a := newIsolatedTestApp(t)
	t.Cleanup(a.stopAllServices)
	cfg := ConfigState{Workspace: t.TempDir()}
	cmd := "echo started; echo ready > ready.txt; sleep 5; echo unexpected > late.txt"
	if commandShell(cmd, "").name == "powershell" {
		cmd = "echo started; echo ready > ready.txt; Start-Sleep -Seconds 5; echo unexpected > late.txt"
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	timeout := make(chan time.Time, 1)
	type completion struct {
		result CommandResult
		err    error
	}
	done := make(chan completion, 1)
	go func() {
		result, err := a.runCommandWithTimer(ctx, cfg, CommandRequest{Command: cmd}, timeout)
		done <- completion{result, err}
	}()
	poll := time.NewTicker(5 * time.Millisecond)
	defer poll.Stop()
ready:
	for {
		select {
		case finished := <-done:
			t.Fatalf("command returned before the deadline: %+v", finished)
		case <-ctx.Done():
			t.Fatal("command did not start")
		case <-poll.C:
			if _, err := os.Stat(filepath.Join(cfg.Workspace, "ready.txt")); err == nil {
				break ready
			}
		}
	}
	timeout <- time.Now()
	select {
	case finished := <-done:
		r := finished.result
		if finished.err != nil || !r.TimedOut || r.Cancelled || r.ExitCode == 0 || !strings.Contains(r.Output, "started") {
			t.Fatalf("did not retain the terminal result and output: %+v", finished)
		}
	case <-ctx.Done():
		t.Fatal("command did not terminate at the deadline")
	}
	if services := a.listServices().Services; len(services) != 0 {
		t.Fatalf("timed-out command created a service: %+v", services)
	}
	if _, err := os.Stat(filepath.Join(cfg.Workspace, "late.txt")); !os.IsNotExist(err) {
		t.Fatalf("command executed work after the deadline: %v", err)
	}
}

// Exercise edits through the same scheduler and execution boundary as live runs.
func (a *App) executeLocalEditToolBatch(ctx context.Context, cfg ConfigState, calls []openai.ToolCall) []toolResult {
	results := make([]toolResult, len(calls))
	a.executeToolBatch(ctx, cfg, calls, detectToolBatchConflicts(cfg, calls),
		func(ctx context.Context, _ int, call openai.ToolCall) toolResult {
			return a.executeTool(ctx, cfg, "", call.Function.Name, []byte(call.Function.Arguments))
		}, func(i int, _ openai.ToolCall, result toolResult, _ int64) { results[i] = result })
	return results
}

func TestLocalEditBatchIndependentFileCommits(t *testing.T) {
	t.Parallel()
	for _, noMatch := range []bool{false, true} {
		t.Run(fmt.Sprintf("noMatch=%v", noMatch), func(t *testing.T) {
			a := newIsolatedToolTestApp(t)
			cfg := a.config
			cfg.ToolConcurrency = 1
			var calls []openai.ToolCall
			for _, p := range []string{"a.txt", "b.txt"} {
				if err := os.WriteFile(filepath.Join(cfg.Workspace, p), []byte("old\n"), 0600); err != nil {
					t.Fatal(err)
				}

				oldText := "old"
				if noMatch && p == "b.txt" {
					oldText = "absent"
				}
				raw, _ := json.Marshal(FileTextEdits{Path: p, Changes: []TextChange{{OldText: oldText, NewText: "new"}}})
				calls = append(calls, newToolCall("edit", string(raw)))
			}
			results := make([]toolResult, len(calls))
			a.executeToolBatch(context.Background(), cfg, calls, detectToolBatchConflicts(cfg, calls),
				func(ctx context.Context, i int, c openai.ToolCall) toolResult {
					return a.executeTool(ctx, cfg, "test", c.Function.Name, []byte(c.Function.Arguments))
				},
				func(i int, _ openai.ToolCall, r toolResult, _ int64) { results[i] = r })
			for i, p := range []string{"a.txt", "b.txt"} {
				data, err := os.ReadFile(filepath.Join(cfg.Workspace, p))
				if err != nil {
					t.Fatal(err)
				}
				want := "new\n"
				if noMatch && p == "b.txt" {
					want = "old\n"
				}
				if string(data) != want {
					t.Fatalf("independent edit result: %s=%q want=%q result=%#v", p, data, want, results[i])
				}
				if !noMatch && !results[i].OK {
					t.Fatalf("valid edit %s failed: %#v", p, results[i])
				}
				if noMatch && p == "a.txt" && !results[i].OK {
					t.Fatalf("valid peer edit was cancelled: %#v", results[i])
				}
				if noMatch && p == "b.txt" && (results[i].OK || results[i].ErrorCode != "E_NO_MATCH") {
					t.Fatalf("noMatch edit should fail independently: %#v", results[i])
				}
			}
		})
	}
}

func TestEditsRespectRevokedExtraRoots(t *testing.T) {
	a := newIsolatedToolTestApp(t)
	extra := t.TempDir()
	cfg := a.config
	cfg.ExtraRoots = []string{extra}
	var calls []openai.ToolCall
	for _, name := range []string{"a.txt", "b.txt"} {
		path := filepath.Join(extra, name)
		if err := os.WriteFile(path, []byte("old"), 0600); err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(map[string]any{"path": path, "changes": []TextChange{{OldText: "old", NewText: "new"}}})
		calls = append(calls, newToolCall("edit", string(raw)))
	}
	a.publishSessionExtraRoots("session", nil)
	results := make([]toolResult, len(calls))
	a.executeToolBatch(t.Context(), cfg, calls, detectToolBatchConflicts(cfg, calls),
		func(ctx context.Context, _ int, c openai.ToolCall) toolResult {
			return a.executeTool(ctx, cfg, "session", c.Function.Name, []byte(c.Function.Arguments))
		}, func(i int, _ openai.ToolCall, r toolResult, _ int64) { results[i] = r })
	for i, name := range []string{"a.txt", "b.txt"} {
		if result := results[i]; result.OK || result.ErrorCode != "E_PATH_OUTSIDE" {
			t.Errorf("revoked root still writable: %+v", result)
		}
		if data, err := os.ReadFile(filepath.Join(extra, name)); err != nil || string(data) != "old" {
			t.Errorf("file changed after revocation: %q, %v", data, err)
		}
	}
}

func TestCancelledFileMutationsDoNotWriteAfterLock(t *testing.T) {
	for _, name := range []string{"create", "delete"} {
		t.Run(name, func(t *testing.T) {
			a := newIsolatedToolTestApp(t)
			path := filepath.Join(a.config.Workspace, "kept.txt")
			if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
				t.Fatal(err)
			}
			args := `{"path":"kept.txt","content":"overwritten","overwrite":true}`
			if name == "delete" {
				args = `{"paths":["kept.txt"],"recursive":false}`
			}
			parent, cancel := context.WithCancel(t.Context())
			defer cancel()
			ctx := &editCheckContext{Context: parent, checked: make(chan struct{})}
			done := make(chan toolResult, 1)
			a.fileOpsMu.Lock()
			go func() { done <- a.executeTool(ctx, a.config, "session", name, []byte(args)) }()
			select {
			case <-ctx.checked:
			case <-time.After(3 * time.Second):
				cancel()
				a.fileOpsMu.Unlock()
				t.Fatal("tool did not reach cancellation check")
			}
			cancel()
			a.fileOpsMu.Unlock()
			var result toolResult
			select {
			case result = <-done:
			case <-time.After(3 * time.Second):
				t.Fatal("cancelled tool did not finish")
			}
			if result.OK || result.ErrorCode != "E_CANCELLED" {
				t.Errorf("cancelled %s returned %+v", name, result)
			}
			if data, err := os.ReadFile(path); err != nil || string(data) != "original" {
				t.Errorf("cancelled %s changed file: %q, %v", name, data, err)
			}
		})
	}
}

func TestEditPreservesUTF16AndReadableContent(t *testing.T) {
	t.Parallel()
	a := newIsolatedToolTestApp(t)
	p := filepath.Join(a.config.Workspace, "utf16.txt")
	before := []byte{0xff, 0xfe, 'a', 0, '\r', 0, '\n', 0}
	if err := os.WriteFile(p, before, 0600); err != nil {
		t.Fatal(err)
	}
	args, err := json.Marshal(FileTextEdits{Path: "utf16.txt", Changes: []TextChange{{OldText: "a", NewText: "b"}}})
	if err != nil {
		t.Fatal(err)
	}
	r := a.executeTool(context.Background(), a.config, "", "edit", args)
	if !r.OK {
		t.Fatal(r.Error)
	}
	after, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(after, []byte{0xff, 0xfe, 'b', 0, '\r', 0, '\n', 0}) {
		t.Fatalf("encoding changed: %x", after)
	}
	next, err := a.readFileWithConfig(a.config, ReadFileRequest{Path: "utf16.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(next.Content, "1: b") {
		t.Fatalf("edited UTF16 content must remain readable: %#v", next)
	}
}

func TestEditRollbackPreservesRawUTF16(t *testing.T) {
	t.Parallel()
	a := newIsolatedToolTestApp(t)
	root := a.config.Workspace
	before := []byte{0xff, 0xfe, 'a', 0, '\n', 0}
	if err := os.WriteFile(filepath.Join(root, "a.txt"), before, 0600); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(root, "sub")
	if err := os.Mkdir(sub, 0700); err != nil {
		t.Fatal(err)
	}
	b := filepath.Join(sub, "b.txt")
	if err := os.WriteFile(b, []byte("b\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		if err := os.Chmod(b, 0444); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(b, 0600) })
	} else {
		if err := os.Chmod(sub, 0555); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(sub, 0700) })
	}
	_, err := a.editFiles(t.Context(), a.config, []FileTextEdits{{Path: "a.txt", Changes: []TextChange{{OldText: "a", NewText: "A"}}}, {Path: "sub/b.txt", Changes: []TextChange{{OldText: "b", NewText: "B"}}}})
	if toolErrorCode(err) != "E_EDIT_COMMIT" {
		t.Fatalf("expected commit refusal: %v", err)
	}
	var calls []openai.ToolCall
	for _, file := range []FileTextEdits{
		{Path: "a.txt", Changes: []TextChange{{OldText: "a", NewText: "A"}}},
		{Path: "sub/b.txt", Changes: []TextChange{{OldText: "b", NewText: "B"}}},
	} {
		raw, _ := json.Marshal(file)
		calls = append(calls, newToolCall("edit", string(raw)))
	}
	results := a.executeLocalEditToolBatch(t.Context(), a.config, calls)
	if !results[0].OK || results[1].ErrorCode != "E_EDIT_COMMIT" {
		t.Fatalf("commit error was not assigned to its file: %+v", results)
	}
	after, err := os.ReadFile(filepath.Join(root, "a.txt"))
	want := []byte{0xff, 0xfe, 'A', 0, '\n', 0}
	if err != nil || !bytes.Equal(after, want) {
		t.Fatalf("successful peer edit changed UTF16 encoding: %x %v", after, err)
	}
}

func TestReadBatchKeepsExplicitSourceRangesWhole(t *testing.T) {
	t.Parallel()
	a := newIsolatedToolTestApp(t)
	req := BatchReadRequest{}
	for i := 0; i < 20; i++ {
		p := fmt.Sprintf("file-%d.txt", i)
		if err := os.WriteFile(filepath.Join(a.config.Workspace, p), []byte(strings.Repeat(strings.Repeat("x", 99)+"\n", 100)), 0600); err != nil {
			t.Fatal(err)
		}
		req.Files = append(req.Files, BatchReadFileRequest{Path: p, StartLine: 1, EndLine: 50})
	}
	r, err := a.batchReadFilesWithContext(t.Context(), a.config, req)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range r.Files {
		if f.EndLine != 50 || f.Truncated {
			t.Fatalf("explicit source range was split: %#v", f)
		}
	}
}

func TestLargeLogTailLocalAndRemoteShareReadOnlyContract(t *testing.T) {
	t.Parallel()
	a := newIsolatedToolTestApp(t)
	p := filepath.Join(a.config.Workspace, "big.log")
	if err := os.WriteFile(p, []byte(strings.Repeat("log line\n", 4*1024*1024)+"FINAL_ERROR\n"), 0600); err != nil {
		t.Fatal(err)
	}
	batch, err := a.batchReadFilesWithContext(t.Context(), a.config, BatchReadRequest{Files: []BatchReadFileRequest{
		{Path: "big.log"}, {Path: "big.log", TailLines: 10}, {Path: "big.log", TailLines: 1},
	}})
	if err != nil || len(batch.Files) != 3 || batch.Files[0].ErrorCode != "E_FILE_TOO_LARGE" ||
		batch.Files[2].Editable || !strings.HasSuffix(batch.Files[2].Content, "FINAL_ERROR") || strings.Contains(batch.Files[2].Content, "log line") {
		t.Fatalf("mixed full and tail reads: %+v, %v", batch, err)
	}
	local := batch.Files[1]
	server, alias, remotePath := newSFTPTestApp(t)
	result, err := server.remoteReadFile(t.Context(), RemoteReadFileRequest{Alias: alias, Files: []BatchReadFileRequest{{Path: remotePath(p), TailLines: 10}}})
	if err != nil || len(result.Files) != 1 || result.Files[0].Error != "" {
		t.Fatalf("remote tail: %+v, %v", result, err)
	}
	remote := result.Files[0]
	if local.Editable || remote.Editable || local.Content != remote.Content || !strings.Contains(remote.Content, "FINAL_ERROR") {
		t.Fatalf("tail contract diverged: local=%#v remote=%#v", local, remote)
	}
}

func TestMissingReadKeepsNextStepAndCancellationIsBounded(t *testing.T) {
	t.Parallel()
	a := newIsolatedToolTestApp(t)
	r, err := a.batchReadFilesWithContext(t.Context(), a.config, BatchReadRequest{Files: []BatchReadFileRequest{{Path: "missing.txt"}}})
	if err != nil {
		t.Fatal(err)
	}
	rendered := renderReadResultForModel(*r)
	if outcome := finishToolResult(toolResult{OK: true, Data: r}).Outcome; outcome != toolFailed || !strings.Contains(rendered, "E_PATH_NOT_FOUND") {
		t.Fatalf("missing input lost its next step: %v %q", outcome, rendered)
	}
	for i := 0; i < cap(a.fileReadSlots); i++ {
		a.fileReadSlots <- struct{}{}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cancelled, err := a.batchReadFilesWithContext(ctx, a.config, BatchReadRequest{Files: []BatchReadFileRequest{{Path: "missing.txt"}}})
	if err != nil || len(cancelled.Files) != 1 || cancelled.Files[0].ErrorCode != "E_CANCELLED" {
		t.Fatalf("queued read ignored cancellation: %#v %v", cancelled, err)
	}
}

func TestCommandLogFailureKeepsTailAndReportsPartial(t *testing.T) {
	t.Parallel()
	buf := &limitedBuffer{limit: 8, tail: newRollingBuffer(128)}
	tw := &teeWriter{primary: buf, spillDir: t.TempDir()}
	buf.onTruncate = tw.startSpill
	_, _ = tw.Write([]byte("HEAD123456789"))
	if tw.spill == nil {
		t.Fatal("no spill")
	}
	_ = tw.spill.Close()
	_, err := tw.Write([]byte("FINAL_ERROR"))
	if err != nil {
		t.Fatal("capture failure must not break the child pipe")
	}
	preview, p, _ := finishCommandOutput(tw)
	r := CommandResult{Output: preview, OutputFilePath: p, OutputWarning: commandLogWarning(tw, buf), OutputFileIncomplete: true}
	model := renderCommandResultForModel(r)
	if r.OutputWarning == "" || !strings.Contains(model, "FINAL_ERROR") || !strings.Contains(model, ` partial="`) || strings.Contains(model, ` full="`) {
		t.Fatalf("dishonest or stale output: %s", model)
	}
}

func TestBatchReadGroupsKeepPathCase(t *testing.T) {
	groups := batchReadGroups([]ReadFileRequest{{Path: "ReadMe.txt"}, {Path: "README.txt"}, {Path: "./ReadMe.txt"}})
	if len(groups) != 2 || len(groups[0]) != 2 || groups[0][0] != 0 || groups[0][1] != 2 ||
		len(groups[1]) != 1 || groups[1][0] != 1 {
		t.Fatalf("grouped distinct paths, or failed to share identical paths: %v", groups)
	}
}

func TestLocalBatchReadKeepsDistinctCaseSensitiveFiles(t *testing.T) {
	a := newIsolatedToolTestApp(t)
	dir := a.config.Workspace
	if err := os.WriteFile(filepath.Join(dir, "ReadMe.txt"), []byte("mixed case\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(filepath.Join(dir, "README.txt"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if os.IsExist(err) {
		t.Skip("test filesystem does not have distinct case-sensitive file names")
	}
	if err != nil {
		t.Fatal(err)
	}
	_, writeErr := f.WriteString("capital letters\n")
	if err := f.Close(); writeErr != nil || err != nil {
		t.Fatalf("write case-sensitive fixture: %v, %v", writeErr, err)
	}
	paths := []BatchReadFileRequest{{Path: "ReadMe.txt", StartLine: 1, EndLine: 1}, {Path: "README.txt", StartLine: 1, EndLine: 1}}
	result, err := a.batchReadFilesWithContext(t.Context(), a.config, BatchReadRequest{Files: paths})
	if err != nil || len(result.Files) != 2 {
		t.Fatalf("batch did not retain both files: %+v, %v", result, err)
	}
	for i, want := range []string{"1: mixed case", "1: capital letters"} {
		if file := result.Files[i]; file.Path != paths[i].Path || !strings.Contains(file.Content, want) {
			t.Fatalf("file %d = %q / %q, want %q / %q", i, file.Path, file.Content, paths[i].Path, want)
		}
	}
}
