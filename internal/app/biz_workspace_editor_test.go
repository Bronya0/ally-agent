// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newWorkspaceEditorTestApp(workspace string) *App {
	app := NewApp()
	app.initialized = true
	app.config = ConfigState{Workspace: workspace}
	return app
}

func TestWorkspaceEditorReadSavePreservesTextShape(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sample.txt")
	original := append([]byte{0xEF, 0xBB, 0xBF}, []byte("alpha\r\nbeta\r\n")...)
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}

	app := newWorkspaceEditorTestApp(t.TempDir()) // The active tab can differ from the configured workspace.
	snapshot, err := app.ReadWorkspaceFileAt(WorkspacePathRequest{Workspace: dir, Path: "sample.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Content != "alpha\nbeta\n" || snapshot.LineEnding != "CRLF" {
		t.Fatalf("unexpected normalized snapshot: content=%q ending=%q", snapshot.Content, snapshot.LineEnding)
	}

	events := &captureEventSink{}
	app.events = events
	result, err := app.SaveWorkspaceFile(SaveWorkspaceFileRequest{
		Workspace: dir,
		Path:      "sample.txt",
		Version:   snapshot.Version,
		Content:   "alpha\nBETA\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Version == snapshot.Version {
		t.Fatal("expected saved content to receive a new version")
	}
	written, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	expected := append([]byte{0xEF, 0xBB, 0xBF}, []byte("alpha\r\nBETA\r\n")...)
	if !bytes.Equal(written, expected) {
		t.Fatalf("save did not preserve BOM/CRLF: %q", written)
	}
	payload, _ := events.payload.(map[string]any)
	if events.count != 1 || events.name != "git:changed" || payload["workspace"] != workspaceMapCacheKey(dir) {
		t.Fatalf("save did not refresh workspace Git status: %q %#v", events.name, events.payload)
	}
}

func TestWorkspaceEditorPreservesUTF16AndSnapshotVersion(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sample.txt")
	original := []byte{0xff, 0xfe, 'a', 0, '\r', 0, '\n', 0}
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	app := newWorkspaceEditorTestApp(dir)
	req := WorkspacePathRequest{Path: "sample.txt"}
	snapshot, err := app.ReadWorkspaceFileAt(req)
	if err != nil {
		t.Fatal(err)
	}
	result, err := app.SaveWorkspaceFile(SaveWorkspaceFileRequest{Path: req.Path, Version: snapshot.Version, Content: "汉\n"})
	if err != nil {
		t.Fatal(err)
	}
	want := []byte{0xff, 0xfe, 0x49, 0x6c, '\r', 0, '\n', 0}
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("UTF-16LE on disk = %x, want %x, err=%v", got, want, err)
	}
	next, err := app.ReadWorkspaceFileAt(req)
	if err != nil || next.Content != "汉\n" || result.Version != next.Version ||
		result.SHA256 != next.SHA256 || result.Size != next.Size {
		t.Fatalf("save and reopen disagree: %+v, %+v, %v", result, next, err)
	}
}

func TestWorkspaceEditorRejectsUnrecoverableEncoding(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sample.txt")
	original := []byte{'a', 0, 'b', 0} // Without a BOM, replacing all ASCII loses UTF-16 detection.
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	app := newWorkspaceEditorTestApp(dir)
	snapshot, err := app.ReadWorkspaceFileAt(WorkspacePathRequest{Path: "sample.txt"})
	if err != nil {
		t.Fatal(err)
	}
	events := &captureEventSink{}
	app.events = events
	_, err = app.SaveWorkspaceFile(SaveWorkspaceFileRequest{Path: "sample.txt", Version: snapshot.Version, Content: "汉字"})
	if toolErrorCode(err) != "E_EDIT_ENCODING" {
		t.Fatalf("save should reject unreadable output, got %v", err)
	}
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, original) {
		t.Fatalf("failed save changed the original: %x, %v", got, err)
	}
	if events.name == "git:changed" {
		t.Fatal("failed save signaled a Git change")
	}
}

func TestWorkspaceEditorRejectsStaleSave(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sample.txt")
	if err := os.WriteFile(path, []byte("before\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	app := newWorkspaceEditorTestApp(dir)
	snapshot, err := app.ReadWorkspaceFileAt(WorkspacePathRequest{Path: "sample.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("external\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	_, err = app.SaveWorkspaceFile(SaveWorkspaceFileRequest{
		Path:    "sample.txt",
		Version: snapshot.Version,
		Content: "editor\n",
	})
	if err == nil || !strings.Contains(err.Error(), "E_VERSION_MISMATCH") {
		t.Fatalf("expected stale save to fail with E_VERSION_MISMATCH, got %v", err)
	}
	written, readErr := os.ReadFile(path)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if string(written) != "external\n" {
		t.Fatalf("stale save overwrote external content: %q", written)
	}
}

func TestWorkspaceEditorRejectsOversizedFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "large.txt")
	if err := os.WriteFile(path, bytes.Repeat([]byte{'x'}, workspaceEditorMaxBytes+1), 0o600); err != nil {
		t.Fatal(err)
	}
	app := newWorkspaceEditorTestApp(dir)
	_, err := app.ReadWorkspaceFileAt(WorkspacePathRequest{Path: "large.txt"})
	if err == nil || !strings.Contains(err.Error(), "E_FILE_TOO_LARGE") {
		t.Fatalf("expected oversized file to fail with E_FILE_TOO_LARGE, got %v", err)
	}
}

func TestWorkspaceSVGReadIsBoundedAndCancellationAware(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "image.svg"), []byte("<svg xmlns=\"http://www.w3.org/2000/svg\"><title>ok</title></svg>"), 0o600); err != nil {
		t.Fatal(err)
	}
	app := newWorkspaceEditorTestApp(dir)
	content, err := app.ReadWorkspaceSVGAt(context.Background(), WorkspacePathRequest{Path: "image.svg"})
	if err != nil || !strings.Contains(content, "<title>ok</title>") {
		t.Fatalf("unexpected SVG preview content %q, error %v", content, err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := app.ReadWorkspaceSVGAt(ctx, WorkspacePathRequest{Path: "missing.svg"}); err != context.Canceled {
		t.Fatalf("canceled SVG read should stop before path resolution, got %v", err)
	}

	large := bytes.Repeat([]byte{'x'}, (2<<20)+1)
	if err := os.WriteFile(filepath.Join(dir, "large.svg"), large, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := app.ReadWorkspaceSVGAt(context.Background(), WorkspacePathRequest{Path: "large.svg"}); err == nil || !strings.Contains(err.Error(), "E_FILE_TOO_LARGE") {
		t.Fatalf("oversized SVG should stay bounded, got %v", err)
	}
}

func TestWorkspaceEditorSaveUnchangedMixedLineEndings(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "mixed.txt")
	original := []byte("\uFEFFfirst\r\nsecond\nthird\r")
	if err := os.WriteFile(p, original, 0o600); err != nil {
		t.Fatal(err)
	}
	app := newWorkspaceEditorTestApp(dir)
	snapshot, err := app.ReadWorkspaceFileAt(WorkspacePathRequest{Path: "mixed.txt"})
	if err != nil {
		t.Fatal(err)
	}
	events := &captureEventSink{}
	app.events = events
	result, err := app.SaveWorkspaceFile(SaveWorkspaceFileRequest{Path: "mixed.txt", Version: snapshot.Version, Content: snapshot.Content})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(p); err != nil || !bytes.Equal(got, original) {
		t.Fatalf("unchanged editor save rewrote bytes: %q %v", got, err)
	}
	if result.Version != snapshot.Version || result.Size != snapshot.Size || events.count != 0 {
		t.Fatalf("unchanged save changed the snapshot or emitted an event: %+v, %d", result, events.count)
	}
}

func TestWorkspaceEditorPreservesLegacyCRLineEndings(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "legacy.txt")
	if err := os.WriteFile(p, []byte("first\rsecond\r"), 0o600); err != nil {
		t.Fatal(err)
	}
	app := newWorkspaceEditorTestApp(dir)
	req := WorkspacePathRequest{Path: "legacy.txt"}
	snapshot, err := app.ReadWorkspaceFileAt(req)
	if err != nil || snapshot.Content != "first\nsecond\n" {
		t.Fatalf("read legacy text: %+v, %v", snapshot, err)
	}
	result, err := app.SaveWorkspaceFile(SaveWorkspaceFileRequest{Path: req.Path, Version: snapshot.Version, Content: "first\nSECOND\n"})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(p); err != nil || string(got) != "first\rSECOND\r" {
		t.Fatalf("legacy CR changed on save: %q %v", got, err)
	}
	next, err := app.ReadWorkspaceFileAt(req)
	if err != nil || next.Version != result.Version || next.LineEnding != "CR" {
		t.Fatalf("saved version did not match reopened CR text: %+v, %+v, %v", result, next, err)
	}
}
