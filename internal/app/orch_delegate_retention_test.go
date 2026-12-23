// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"fmt"
	"testing"
)

func TestDelegateReplaySurvivesDisplayRetention(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	g := newDelegateGroup()
	keep := func(id, session string, start int64) *SubagentRun {
		r := &SubagentRun{ID: id, SessionID: session, Status: "completed", StartTime: start, control: &delegateControl{group: g}, ToolCalls: []SubToolEvent{{ToolCallID: "display-only"}}}
		r.addMessage("question", "obsolete question")
		r.notifyParent("report", id+" report")
		r.control = nil
		a.subRuns[id] = r
		return r
	}
	first := keep("old-a", "s", 1)
	second := keep("old-b", "s", 2)
	foreign := keep("other", "other-session", 3)
	confirmed := keep("acknowledged", "s", 4)
	a.confirmDelegateMessage(confirmed, confirmed.Exchange[1].Seq)
	for i := range maxFinishedSubagents {
		id := fmt.Sprintf("new-%d", i)
		a.subRuns[id] = &SubagentRun{ID: id, SessionID: "elsewhere", Status: "completed", StartTime: int64(i + 5)}
	}
	a.pruneSubagentRecords()
	if got := a.GetSubagents(); len(got) != maxFinishedSubagents {
		t.Fatalf("finished display cap changed: %d", len(got))
	}
	if len(a.delegateUnreceived) != 3 || a.delegateUnreceived[first.ID] != first || a.delegateUnreceived[confirmed.ID] != nil {
		t.Fatalf("retained wrong records: %+v", a.delegateUnreceived)
	}
	if len(first.ToolCalls) != 0 {
		t.Fatal("retained evicted display tool log")
	}

	// The original group's pending list and replay can both name one report;
	// only the unacknowledged reports of this session may be replayed.
	current := newDelegateGroup()
	current.pending = []delegateUpdate{{run: second, seq: second.Exchange[1].Seq, kind: "report", text: "old-b report"}}
	updates := a.takeDelegateUpdatesForSession(current, "s")
	if len(updates) != 2 || updates[0].run != first || updates[1].run != second {
		t.Fatalf("wrong order, duplicated report or crossed session: %+v", updates)
	}
	if got := a.takeDelegateUpdatesForSession(current, "s"); len(got) != 0 {
		t.Fatalf("same run repeated replay: %+v", got)
	}
	// A failed turn does not acknowledge anything; another run sees the same reports.
	replay := a.takeDelegateUpdatesForSession(newDelegateGroup(), "s")
	if len(replay) != 2 || replay[0].run != first || replay[1].run != second {
		t.Fatalf("lost unacknowledged report: %+v", replay)
	}
	a.confirmDelegateUpdates(replay)
	if len(a.delegateUnreceived) != 1 || a.delegateUnreceived[foreign.ID] != foreign {
		t.Fatalf("receipt did not retire only the delivered reports: %+v", a.delegateUnreceived)
	}
	if got := a.takeDelegateUpdatesForSession(newDelegateGroup(), "s"); len(got) != 0 {
		t.Fatalf("acknowledged reports replayed: %+v", got)
	}
	if err := a.ReleaseSession("other-session"); err != nil {
		t.Fatal(err)
	}
	if len(a.delegateUnreceived) != 0 {
		t.Fatal("session release leaked retained delegate report")
	}
}
