// SPDX-License-Identifier: GPL-3.0-only
package app

import "testing"

func TestDelegateUpdatePreviewsIncludeReportStopReason(t *testing.T) {
	a := &App{}
	run := &SubagentRun{ID: "child", Role: "review", Status: "completed", StopReason: "step_limit"}
	updates := []delegateUpdate{
		{run: run, kind: "report", text: "report body"},
		{run: run, kind: "question", text: "question body"},
	}
	rows := a.delegateUpdatePreviews(updates)
	if len(rows) != 2 {
		t.Fatalf("previews=%#v", rows)
	}
	report, question := rows[0], rows[1]
	if report["id"] != run.ID || report["role"] != run.Role || report["status"] != run.Status || report["stopReason"] != run.StopReason {
		t.Fatalf("completion preview lost status metadata: %#v", report)
	}
	if len(report) != 4 {
		t.Fatalf("report preview contains unexpected fields: %#v", report)
	}
	if question["status"] != "waiting" || len(question) != 3 {
		t.Fatalf("question preview should contain only identity and waiting status: %#v", question)
	}
}
