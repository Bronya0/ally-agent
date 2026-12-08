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

	openai "github.com/sashabaranov/go-openai"
)

func TestLocalEditStageIndependentFileCommits(t *testing.T) {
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
				calls = append(calls, stagedCall("edit", string(raw)))
			}
			results := make([]toolResult, len(calls))
			a.executeStagedToolBatch(context.Background(), cfg, calls, detectToolBatchConflicts(cfg, calls),
				func(ctx context.Context, i int, c openai.ToolCall) toolResult {
					return a.executeTool(ctx, cfg, "test", c.Function.Name, []byte(c.Function.Arguments))
				},
				func(i int, _ openai.ToolCall, r toolResult, _ int64) { results[i] = r }, a.executeLocalEditToolBatch)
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
	_, err := a.editFilesWithConfig(a.config, []FileTextEdits{{Path: "a.txt", Changes: []TextChange{{OldText: "a", NewText: "A"}}}, {Path: "sub/b.txt", Changes: []TextChange{{OldText: "b", NewText: "B"}}}})
	if toolErrorCode(err) != "E_EDIT_COMMIT" {
		t.Fatalf("expected commit refusal: %v", err)
	}
	var calls []openai.ToolCall
	for _, file := range []FileTextEdits{
		{Path: "a.txt", Changes: []TextChange{{OldText: "a", NewText: "A"}}},
		{Path: "sub/b.txt", Changes: []TextChange{{OldText: "b", NewText: "B"}}},
	} {
		raw, _ := json.Marshal(file)
		calls = append(calls, stagedCall("edit", string(raw)))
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
	r, err := a.batchReadFilesWithConfig(a.config, req)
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
	local, err := a.readFileWithConfig(a.config, ReadFileRequest{Path: "big.log", StartLine: -10})
	if err != nil {
		t.Fatal(err)
	}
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

func TestMissingReadBlocksDependentStageAndCancellationIsBounded(t *testing.T) {
	t.Parallel()
	a := newIsolatedToolTestApp(t)
	r, err := a.batchReadFilesWithConfig(a.config, BatchReadRequest{Files: []BatchReadFileRequest{{Path: "missing.txt"}}})
	if err != nil {
		t.Fatal(err)
	}
	rendered := renderReadResultForModel(*r)
	if toolStageSucceeded(toolResult{OK: true, Data: r}) || !strings.Contains(rendered, "E_PATH_NOT_FOUND") {
		t.Fatalf("missing input lost its next step: %q", rendered)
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
	p, _ := finalizeCommandSpill(tw, buf)
	r := CommandResult{Output: commandOutputPreview(buf, p), OutputFilePath: p, OutputWarning: commandLogWarning(tw, buf), OutputFileIncomplete: true}
	model := renderCommandResultForModel(r)
	if r.OutputWarning == "" || !strings.Contains(model, "FINAL_ERROR") || !strings.Contains(model, ` partial="`) || strings.Contains(model, ` full="`) {
		t.Fatalf("dishonest or stale output: %s", model)
	}
}
