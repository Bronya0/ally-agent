// SPDX-License-Identifier: GPL-3.0-only
//
// Copyright (C) 2026 tangssst <tangssst@qq.com>
// GitHub: https://github.com/Bronya0/ally-agent
//
// This file is part of ally-agent, licensed under the GNU General
// Public License v3. See the LICENSE file for details.
package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestToolExecutionRefreshesLiveExtraRoots(t *testing.T) {
	t.Setenv("ALLY_DATA_DIR", t.TempDir())
	a := newIsolatedTestApp(t)
	workspace, extra := t.TempDir(), t.TempDir()
	stale := ConfigState{Workspace: workspace}
	target := filepath.Join(extra, "notes.txt")
	args, err := json.Marshal(CreateFileRequest{Path: target, Content: "approved"})
	if err != nil {
		t.Fatal(err)
	}
	call := func(session string, cfg ConfigState) toolResult {
		return a.executeTool(context.Background(), cfg, session, "create", args)
	}
	if result := call("session", stale); result.ErrorCode != "E_PATH_OUTSIDE" {
		t.Fatalf("unapproved directory: %+v", result)
	}
	if err := a.SetSessionExtraRoots("session", []string{extra}); err != nil {
		t.Fatal(err)
	}
	if result := call("other", stale); result.ErrorCode != "E_PATH_OUTSIDE" {
		t.Fatalf("another session gained access: %+v", result)
	}
	if result := call("session", stale); !result.OK {
		t.Fatalf("live grant did not override stale batch config: %+v", result)
	}
	if contents, err := os.ReadFile(target); err != nil || string(contents) != "approved" {
		t.Fatalf("created file = %q, err=%v", contents, err)
	}
	if err := a.SetSessionExtraRoots("session", nil); err != nil {
		t.Fatal(err)
	}
	stale.ExtraRoots = []string{extra}
	if result := call("session", stale); result.ErrorCode != "E_PATH_OUTSIDE" {
		t.Fatalf("revoked grant survived in batch config: %+v", result)
	}
}

// 会话附加工作区的活记录必须当轮生效：run 起步时冻结的 cfg 只是快照，运行中
// （含模型 ask 暂停期间）加/删只能靠这条记录追上围栏。
func TestLiveExtraRootsReachTheFence(t *testing.T) {
	t.Setenv("ALLY_DATA_DIR", t.TempDir())
	workspace := t.TempDir()
	extra := t.TempDir()
	app := newIsolatedTestApp(t)
	if app.sessionExtraRoots == nil {
		t.Fatal("NewApp must initialize sessionExtraRoots")
	}
	cfg := ConfigState{Workspace: workspace}
	target := filepath.Join(extra, "notes.txt")

	// 从未发布过列表的会话保持请求带的那份，不被活记录改动。
	roots, err := workspaceRoots(app.cfgWithLiveExtraRoots("s1", cfg))
	if err != nil || len(roots) != 1 || !samePath(roots[0], workspace) {
		t.Fatalf("an unpublished session must keep the request's roots, got %v err=%v", roots, err)
	}
	if _, err := resolveWritableFilePath(roots, target); toolErrorCode(err) != "E_PATH_OUTSIDE" {
		t.Fatalf("an outside write must be refused before the root is published, got %v", err)
	}

	// 发布后：同一种写法（带空格/带分隔符）只算一条，且立刻进入本轮的写根。
	if err := app.SetSessionExtraRoots("s1", []string{extra, extra + string(filepath.Separator) + "  "}); err != nil {
		t.Fatal(err)
	}
	roots, err = workspaceRoots(app.cfgWithLiveExtraRoots("s1", cfg))
	if err != nil {
		t.Fatal(err)
	}
	if len(roots) != 2 || !samePath(roots[1], extra) {
		t.Fatalf("the published root must reach the run's roots, got %v", roots)
	}
	if _, err := resolveWritableFilePath(roots, target); err != nil {
		t.Fatalf("the fence must accept a write into the published root, got %v", err)
	}

	// 记录按会话隔离：另一个会话拿不到别人的附加工作区。
	if other, _ := workspaceRoots(app.cfgWithLiveExtraRoots("s2", cfg)); len(other) != 1 {
		t.Fatalf("another session must not inherit the published root, got %v", other)
	}

	// 运行中删除同样当轮生效：列表清空后写回区外立刻被拒。
	if err := app.SetSessionExtraRoots("s1", nil); err != nil {
		t.Fatal(err)
	}
	roots, err = workspaceRoots(app.cfgWithLiveExtraRoots("s1", cfg))
	if err != nil {
		t.Fatal(err)
	}
	if len(roots) != 1 {
		t.Fatalf("a removed root must be gone from the run's roots, got %v", roots)
	}
	if _, err := resolveWritableFilePath(roots, target); toolErrorCode(err) != "E_PATH_OUTSIDE" {
		t.Fatalf("an outside write must be refused again after the root is removed, got %v", err)
	}
}

// 同一份根列表只有一种写法：否则通知会因重排/重拼而误报「变了」。
func TestNormalizeExtraRootsIsOneForm(t *testing.T) {
	got := normalizeExtraRoots([]string{" /a/ ", "/a", "", "/b"})
	if len(got) != 2 || got[0] != "/a" || got[1] != "/b" {
		t.Fatalf("normalized roots = %v, want [/a /b]", got)
	}
	// 空列表必须是 []（非 nil）：通知里要序列化成 []，nil 会退化成 null。
	if empty := normalizeExtraRoots(nil); empty == nil || len(empty) != 0 {
		t.Fatalf("an empty list must stay a non-nil empty slice, got %#v", empty)
	}
}

// 空会话 id 不是合法上报目标：它会让记录落进一个谁也读不到的键。
func TestSetSessionExtraRootsRequiresSessionID(t *testing.T) {
	t.Parallel()
	app := newIsolatedTestApp(t)
	if err := app.SetSessionExtraRoots("  ", []string{t.TempDir()}); err == nil {
		t.Fatal("an empty session id must be refused")
	}
	if len(app.sessionExtraRoots) != 0 {
		t.Fatalf("a refused publish must not write anything, got %v", app.sessionExtraRoots)
	}
}

func TestSaveSessionExtraRootsUpdatesIndexOnlyWithoutRecreatingMissingSession(t *testing.T) {
	t.Setenv("ALLY_DATA_DIR", t.TempDir())
	a := newIsolatedTestApp(t)
	entry := SessionIndexEntry{ID: "index-only", Workspace: t.TempDir(), Title: "Keep title", ExtraRoots: []string{t.TempDir()}}
	if err := a.SaveSessionIndex(entry); err != nil {
		t.Fatal(err)
	}
	if err := a.SaveSessionExtraRoots(entry.ID, nil); err != nil {
		t.Fatal(err)
	}
	saved, err := a.LoadSession(entry.ID)
	if err != nil || saved.HasSnapshot || saved.Title != entry.Title || len(saved.ExtraRoots) != 0 {
		t.Fatalf("index-only revoke: snapshot=%#v err=%v", saved, err)
	}
	if err := a.SaveSessionExtraRoots("missing", entry.ExtraRoots); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing session update error = %v, want os.ErrNotExist", err)
	}
	if _, err := a.LoadSession("missing"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a discarded update recreated the session: %v", err)
	}
}

// Model the actual ordering without racing the scheduler: capture the request,
// publish the composer's edit, then admit the request with its old config.
func TestChatAdmissionDoesNotUndoExplicitExtraRootsEdit(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"id\":\"test\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ready\"}}]}\n\ndata: {\"id\":\"test\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()
	finished := make(chan string, 4)
	a.events = nativeEventSink{send: func(name string, _ any) {
		if name == "run:done" || name == "run:error" {
			finished <- name
		}
	}}
	t.Cleanup(func() {
		if err := a.ShutdownNative(); err != nil {
			t.Error(err)
		}
	})
	extra, replacement := filepath.ToSlash(t.TempDir()), filepath.ToSlash(t.TempDir())
	for _, tc := range []struct {
		name, session string
		requested     []string
		edit          bool
		want          []string
	}{
		{"initial seed", "ordinary", []string{extra}, false, []string{extra}},
		{"next seed without an edit", "ordinary", []string{replacement}, false, []string{replacement}},
		{"revocation", "revoked", []string{extra}, true, nil},
		{"replacement", "replacement", []string{extra}, true, []string{replacement}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := ConfigState{Workspace: a.config.Workspace, ProviderName: "test", Model: "mock", APIFormat: "openai",
				BaseURL: srv.URL, APIKey: "test", MaxTokens: 128, ExtraRoots: tc.requested}
			req := ChatRequest{SessionID: tc.session, Message: "hello", Config: cfg}
			if tc.edit {
				if err := a.SetSessionExtraRoots(req.SessionID, tc.want); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := a.StartChat(req); err != nil {
				t.Fatal(err)
			}
			if got := a.cfgWithLiveExtraRoots(req.SessionID, cfg).ExtraRoots; got == nil || !slices.Equal(got, tc.want) {
				t.Errorf("live roots after admission = %#v, want %#v", got, tc.want)
			}
			select {
			case e := <-finished:
				if e != "run:done" {
					t.Fatalf("test model run ended in %s", e)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("local test model did not finish")
			}
		})
	}
}
