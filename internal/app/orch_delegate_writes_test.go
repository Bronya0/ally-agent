// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"context"
	"testing"
)

func TestInFlightFileMutationGuardSpansChats(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	cfg := ConfigState{Workspace: t.TempDir()}
	parent := context.WithValue(t.Context(), delegateGroupKey{}, newDelegateGroup())
	workerParent := context.WithValue(t.Context(), delegateGroupKey{}, newDelegateGroup())
	worker, err := a.registerDelegate(workerParent, &SubagentRun{ID: "worker", SessionID: "child-chat"})
	if err != nil {
		t.Fatal(err)
	}
	hold := func(ctx context.Context, name, body string) func() {
		t.Helper()
		unlock, err := a.guardDelegateWrites(ctx, cfg, name, []byte(body))
		if err != nil || unlock == nil {
			t.Fatalf("guard %s: %v", name, err)
		}
		return unlock
	}
	release := hold(parent, "create", "{\"path\":\"folder/shared.txt\",\"content\":\"parent\"}")
	if res := a.executeTool(worker, cfg, "child-chat", "create", []byte("{\"path\":\"folder/shared.txt\",\"content\":\"child\"}")); res.OK || res.ErrorCode != "E_WRITE_CONFLICT" {
		t.Fatalf("concurrent child write was not rejected: %+v", res)
	}
	if res := a.executeTool(worker, cfg, "child-chat", "delete", []byte("{\"paths\":[\"folder\",\"unrelated.txt\"]}")); res.OK || res.ErrorCode != "E_WRITE_CONFLICT" {
		t.Fatalf("concurrent containing delete was not rejected: %+v", res)
	}
	// A rejected multi-target operation leaves none of its paths held.
	hold(worker, "create", "{\"path\":\"unrelated.txt\",\"content\":\"independent\"}")()
	release()
	// The worker can now acquire that path, with no per-assignment file list.
	workerRelease := hold(worker, "create", "{\"path\":\"folder/shared.txt\",\"content\":\"child\"}")
	if res := a.executeTool(parent, cfg, "parent-chat", "create", []byte("{\"path\":\"folder/shared.txt\",\"content\":\"parent\"}")); res.OK || res.ErrorCode != "E_WRITE_CONFLICT" {
		t.Fatalf("concurrent parent write was not rejected: %+v", res)
	}
	workerRelease()
	if res := a.executeTool(worker, cfg, "child-chat", "create", []byte("{\"path\":\"released.txt\",\"content\":\"child\"}")); !res.OK {
		t.Fatalf("valid worker write failed after in-flight locks released: %+v", res)
	}
	hold(parent, "create", "{\"path\":\"folder/shared.txt\",\"content\":\"can retry\"}")()
}

func TestInFlightRemoteMutationGuardUsesResolvedEndpoint(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	cfg := ConfigState{Workspace: t.TempDir()}
	a.sshClusters["stable-id"] = SSHServerNode{ID: "stable-id", Alias: "Build host", Host: "EXAMPLE.invalid", Username: "deploy", Port: 2222}
	// Probe the guard directly; no SSH connection is made by these checks.
	create := []byte("{\"alias\":\"Build host\",\"path\":\"/srv/app/data.txt\",\"content\":\"new\"}")
	unlock, err := a.guardDelegateWrites(t.Context(), cfg, "remote_create_file", create)
	if err != nil || unlock == nil {
		t.Fatalf("remote alias did not get a write guard: %v", err)
	}
	body := []byte("{\"alias\":\"ssh://maintainer@example.invalid:2222\",\"paths\":[\"/srv/app\"]}")
	if another, guardErr := a.guardDelegateWrites(t.Context(), cfg, "remote_delete_path", body); guardErr == nil {
		if another != nil {
			another()
		}
		t.Fatal("same remote host through another spelling/account escaped protection")
	}
	// Same hostname and path, distinct forwarded port: separate endpoint.
	other := []byte("{\"alias\":\"example.invalid:2223\",\"paths\":[\"/srv/app\"]}")
	if another, err := a.guardDelegateWrites(t.Context(), cfg, "remote_delete_path", other); err != nil || another == nil {
		t.Fatalf("unrelated remote port was blocked: %v", err)
	} else {
		another()
	}
	// Collision detection is not authorization. A registered node without
	// a workspace grant must still be refused by the executor.
	if got := a.executeTool(t.Context(), cfg, "worker", "remote_create_file", create); got.OK || got.ErrorCode != "E_SERVER_UNAUTHORIZED" {
		t.Fatalf("remote tool did not preserve workspace authorization: %+v", got)
	}
	unlock()
	if again, err := a.guardDelegateWrites(t.Context(), cfg, "remote_delete_path", body); err != nil || again == nil {
		t.Fatalf("remote guard did not release at call exit: %v", err)
	} else {
		again()
	}
}
