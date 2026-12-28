// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ally-dev/internal/tools/edit"
	"ally-dev/internal/tools/read"
)

func TestNoopEditNeverRewritesMixedLineEndings(t *testing.T) {
	a := newIsolatedToolTestApp(t)
	const original = "alpha\r\nbeta\n"
	target := filepath.Join(a.config.Workspace, "source.txt")
	if err := os.WriteFile(target, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	req := FileTextEdits{Path: "source.txt", Changes: []TextChange{{OldText: "alpha", NewText: "alpha"}}}
	local, err := a.editFiles(t.Context(), a.config, []FileTextEdits{req})
	if err != nil || len(local.Files) != 1 || local.Files[0].Classification != "noop" ||
		local.Files[0].AfterSHA256 != local.Files[0].BeforeSHA256 {
		t.Fatalf("local no-op changed the source: %+v, %v", local, err)
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != original {
		t.Fatalf("unexpected on-disk bytes: %q, %v", got, err)
	}
	remote, err := applyRemoteEdit("example.invalid", req, remoteRawFile{Path: "/source.txt", Data: []byte(original)}, func([]byte, string) error {
		t.Fatal("no-op remote edit wrote the file")
		return nil
	})
	if err != nil || remote.Classification != "noop" || remote.AfterSHA256 != remote.BeforeSHA256 {
		t.Fatalf("remote no-op changed the source: %+v, %v", remote, err)
	}
}

func TestEditRejectsMergedMixedLineEndings(t *testing.T) {
	a := newIsolatedToolTestApp(t)
	const original = "a\rb\nc"
	target := filepath.Join(a.config.Workspace, "source.txt")
	if err := os.WriteFile(target, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	req := FileTextEdits{Path: "source.txt", Changes: []TextChange{{OldText: "b", NewText: ""}}}
	if _, err := a.editFiles(t.Context(), a.config, []FileTextEdits{req}); err == nil || !strings.Contains(err.Error(), "E_EDIT_ENCODING") {
		t.Fatalf("expected incompatible line endings to be rejected, got %v", err)
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != original {
		t.Fatalf("rejected edit changed source: %q, %v", got, err)
	}
}

func TestRealEditPreservesMixedLineEndingsAndHashes(t *testing.T) {
	utf16LE := func(s string) []byte {
		// ASCII fixture intentionally exercises BOM-marked UTF-16.
		out := []byte{0xff, 0xfe}
		for _, c := range []byte(s) {
			out = append(out, c, 0)
		}
		return out
	}
	for _, tc := range []struct {
		name          string
		before, after []byte
		changes       []TextChange
	}{
		{"single", []byte("a\nb\r\nc\nd\n"), []byte("a\nb\r\nchanged\nd\n"), []TextChange{{OldText: "c", NewText: "changed"}}},
		{"bom and multiple matches", []byte("\uFEFFsame\r\nsame\nkeep\r\nremove\nlast"), []byte("\uFEFFnew\r\nnew\nkeep\r\nlast"), []TextChange{{OldText: "same", NewText: "new", ReplaceAll: true}, {OldText: "remove\n", NewText: ""}}},
		{"mixed shared lines", []byte("lead\nfirst\r\nkeep\nlast\r\nend\n"), []byte("lead\nnewfirst\r\nnewextra\r\nkeep\nnewlast\r\nend\n"), []TextChange{{OldText: "first\nkeep\nlast", NewText: "newfirst\nnewextra\nkeep\nnewlast"}}},
		{"nearby insert", []byte("old\na\r\nb\n"), []byte("old\na\r\nextra\r\nb\n"), []TextChange{{OldText: "a", NewText: "a\nextra"}}},
		{"legacy CR", []byte("old\na\rb\r\n"), []byte("old\nnew\rb\r\n"), []TextChange{{OldText: "a", NewText: "new"}}},
		{"utf16", utf16LE("a\nb\r\nc\nd\n"), utf16LE("a\nb\r\nchanged\nd\n"), []TextChange{{OldText: "c", NewText: "changed"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := newIsolatedToolTestApp(t)
			path := filepath.Join(a.config.Workspace, "mixed.txt")
			if err := os.WriteFile(path, tc.before, 0600); err != nil {
				t.Fatal(err)
			}
			req := FileTextEdits{Path: "mixed.txt", Changes: tc.changes}
			local, err := a.editFiles(t.Context(), a.config, []FileTextEdits{req})
			if err != nil {
				t.Fatal(err)
			}
			actual, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(actual, tc.after) {
				t.Fatalf("local bytes %q want %q; %v", actual, tc.after, err)
			}
			beforeDecoded, err := read.DecodeTextBytes(tc.before)
			if err != nil {
				t.Fatal(err)
			}
			afterDecoded, err := read.DecodeTextBytes(tc.after)
			if err != nil {
				t.Fatal(err)
			}
			wantHash := read.HashBytes(afterDecoded)
			if local.Files[0].AfterSHA256 != wantHash {
				t.Fatalf("local hash %s want %s", local.Files[0].AfterSHA256, wantHash)
			}
			publishes := 0
			remote, err := applyRemoteEdit("example.invalid", req, remoteRawFile{Path: "/mixed.txt", Data: beforeDecoded, RawData: tc.before}, func(raw []byte, expectedVersion string) error {
				publishes++
				if !bytes.Equal(raw, tc.after) || expectedVersion != read.HashBytes(tc.before) {
					t.Fatalf("incorrect remote bytes %q or version %s", raw, expectedVersion)
				}
				return nil
			})
			if err != nil || publishes != 1 || remote.AfterSHA256 != wantHash {
				t.Fatalf("remote receipt %+v, publishes %d, error %v", remote, publishes, err)
			}
			if tc.name == "single" && (local.Files[0].AddedLines != 1 || local.Files[0].RemovedLines != 1 || remote.AddedLines != 1 || remote.RemovedLines != 1) {
				t.Fatalf("unexpected diff counts: local=%+v remote=%+v", local.Files[0], remote)
			}
		})
	}
}

func TestReadSnapshotSupportsTextDeletion(t *testing.T) {
	t.Parallel()
	a := newIsolatedToolTestApp(t)
	target := filepath.Join(a.config.Workspace, "source.txt")
	original := []byte("keep\ndelete me\nkeep\n")
	if err := os.WriteFile(target, original, 0600); err != nil {
		t.Fatal(err)
	}
	result, err := a.batchReadFilesWithContext(t.Context(), a.config, BatchReadRequest{Files: []BatchReadFileRequest{{Path: "source.txt", StartLine: 2, EndLine: 2}}})
	if err != nil || len(result.Files) != 1 {
		t.Fatalf("read failed: %+v %v", result, err)
	}
	local := result.Files[0]
	remote, err := buildRemoteReadResultItem(remoteRawFile{Path: "/srv/source.txt", Data: original, Size: int64(len(original))}, BatchReadFileRequest{StartLine: 2, EndLine: 2})
	if err != nil {
		t.Fatal(err)
	}
	for name, item := range map[string]BatchReadResultItem{"local": local, "remote": remote} {
		if !item.Editable || item.Content != "2: delete me" {
			t.Fatalf("%s read lost the text edit snapshot: %+v", name, item)
		}
		raw, err := json.Marshal(item)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil {
			t.Fatal(err)
		}
		if _, exists := fields["rangeToken"]; exists {
			t.Fatalf("%s read still returns a removed edit credential: %s", name, raw)
		}
		if _, exists := fields["version"]; exists {
			t.Fatalf("%s read still returns an edit version: %s", name, raw)
		}
	}
	edited, err := a.editFiles(t.Context(), a.config, []FileTextEdits{{Path: "source.txt", Changes: []TextChange{{OldText: "delete me\n", NewText: ""}}}})
	if err != nil || edited.Replacements != 1 || len(edited.Files) != 1 {
		t.Fatalf("text deletion failed: %+v %v", edited, err)
	}
	actual, err := os.ReadFile(target)
	if err != nil || string(actual) != "keep\nkeep\n" {
		t.Fatalf("text deletion changed the wrong source: %q %v", actual, err)
	}
}

// Removed replacement-scope parameters stay out of the declaration, so they are
// dropped with a warning instead of failing the call: refusing cost a model round
// trip for a value nothing reads. The edit then spans what oldText matches, and an
// ambiguous match is still refused by the unique-match rule.
func TestEditArgumentGateDropsRemovedConstraints(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"edit", "remote_edit"} {
		for _, key := range []string{"lineRange", "rangeToken"} {
			t.Run(name+"/"+key, func(t *testing.T) {
				args := []byte(`{"alias":"dev","path":"/source.txt","changes":[{"oldText":"same","newText":"new","` + key + `":{"start":2}}]}`)
				if name == "edit" {
					args = []byte(strings.Replace(string(args), `"alias":"dev",`, "", 1))
				}
				req := &RemoteEditRequest{}
				err, warnings := decodeToolArguments(name, args, req)
				if err != nil {
					t.Fatalf("a removed constraint must not fail the call: %v", err)
				}
				if len(warnings) == 0 || !strings.Contains(strings.Join(warnings, " "), key) {
					t.Fatalf("the dropped constraint must be named: %v", warnings)
				}
				if len(req.Changes) != 1 || req.Changes[0].OldText != "same" || req.Changes[0].NewText != "new" {
					t.Fatalf("unexpected decoded changes: %+v", req.Changes)
				}
			})
		}
	}
}

func TestEditUncertainCharactersLeaveSourceUntouched(t *testing.T) {
	t.Parallel()
	a := newIsolatedToolTestApp(t)
	target := filepath.Join(a.config.Workspace, "source.txt")
	original := []byte("keep\nvalue ‘old’\nkeep\n")
	if err := os.WriteFile(target, original, 0600); err != nil {
		t.Fatal(err)
	}
	req := FileTextEdits{Path: "source.txt", Changes: []TextChange{
		{OldText: "keep\nvalue", NewText: "kept\nvalue"},
		{OldText: "'old'", NewText: "‘new’"},
	}}
	_, err := a.editFiles(t.Context(), a.config, []FileTextEdits{req})
	if toolErrorCode(err) != "E_NO_MATCH" {
		t.Fatalf("uncertain local source was accepted: %v", err)
	}
	actual, err := os.ReadFile(target)
	if err != nil || string(actual) != string(original) {
		t.Fatalf("rejected edit committed part of the batch: %q %v", actual, err)
	}
	_, err = applyRemoteEdit("example.invalid", req, remoteRawFile{Path: "/source.txt", Data: original}, func([]byte, string) error {
		t.Fatal("unmatched remote edit reached publish")
		return nil
	})
	if toolErrorCode(err) != "E_NO_MATCH" {
		t.Fatalf("remote edit bypassed shared source validation: %v", err)
	}
	req.Changes[1].OldText = "‘old’"
	result, err := a.editFiles(t.Context(), a.config, []FileTextEdits{req})
	if err != nil || result.Replacements != 2 {
		t.Fatalf("exact retry failed: %+v %v", result, err)
	}
	actual, err = os.ReadFile(target)
	if err != nil || string(actual) != "kept\nvalue ‘new’\nkeep\n" {
		t.Fatalf("exact retry changed unrelated characters: %q %v", actual, err)
	}
}

func TestEditRecoversFromUnsafeIndentationRebase(t *testing.T) {
	t.Parallel()
	a := newIsolatedToolTestApp(t)
	const exact = "\tstep()\n\tfinish()"
	const original = "begin\n" + exact + "\nend\n"
	target := filepath.Join(a.config.Workspace, "source.txt")
	if err := os.WriteFile(target, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	req := FileTextEdits{Path: "source.txt", Changes: []TextChange{
		{OldText: "end\n", NewText: "done\n"},
		{OldText: "  step()\n  finish()", NewText: "  step()\n  check()\n  finish()"},
	}}
	result := a.executeTool(t.Context(), a.config, "", "edit", encodedToolArgs(t, req))
	if result.OK || result.ErrorCode != "E_NO_MATCH" {
		t.Fatalf("unsafe rebase was not refused: %+v", result)
	}
	modelResult := compactToolResultForModel("edit", result, "")
	_, detailJSON, found := strings.Cut(modelResult, "\ndetails: ")
	var details edit.MatchErrorDetails
	if err := json.Unmarshal([]byte(detailJSON), &details); !found || err != nil {
		t.Fatalf("model did not receive structured recovery details: %q", modelResult)
	}
	if details.ChangeIndex != 2 || details.MatchType != "indentation" || details.MatchCount != 1 || len(details.Candidates) != 1 {
		t.Fatalf("wrong failed change or candidates: %+v", details)
	}
	candidate := details.Candidates[0]
	if candidate.Line != 2 || candidate.StartLine != 1 || candidate.EndLine != 4 || !strings.Contains(candidate.Preview, exact) {
		t.Fatalf("wrong original source or line range: %+v", candidate)
	}
	if actual, err := os.ReadFile(target); err != nil || string(actual) != original {
		t.Fatalf("rejected edit partially wrote the batch: %q, %v", actual, err)
	}
	req.Changes[1] = TextChange{OldText: exact, NewText: "\tstep()\n\tcheck()\n\tfinish()"}
	if result = a.executeTool(t.Context(), a.config, "", "edit", encodedToolArgs(t, req)); !result.OK {
		t.Fatalf("retry with the original indentation failed: %+v", result)
	}
	if actual, err := os.ReadFile(target); err != nil || string(actual) != "begin\n\tstep()\n\tcheck()\n\tfinish()\ndone\n" {
		t.Fatalf("retry did not apply the entire intended batch: %q, %v", actual, err)
	}
}
