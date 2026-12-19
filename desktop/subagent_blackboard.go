// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	backend "ally-dev/internal/app"
	"ally-dev/locales"
	"fmt"
	"sort"
	"strconv"
	"time"
)

func subagentBlackboardEntry(raw map[string]any) map[string]any {
	direction := str(raw, "direction")
	seq := int64(num(raw, "seq"))
	if (direction != "sent" && direction != "received") || seq <= 0 {
		return nil
	}
	entry := map[string]any{}
	for _, key := range [...]string{"direction", "seq", "from", "to", "type", "replyTo", "body", "at", "truncated"} {
		if value, ok := raw[key]; ok {
			entry[key] = value
		}
	}
	label := locales.Text("收到")
	if direction == "sent" {
		label = locales.Text("发出")
	}
	kind := str(raw, "type")
	switch kind {
	case "finding":
		kind = locales.Text("发现")
	case "question":
		kind = locales.Text("提问")
	case "answer":
		kind = locales.Text("答复")
	case "decision":
		kind = locales.Text("决策")
	case "blocker":
		kind = locales.Text("阻碍")
	case "handoff":
		kind = locales.Text("交接")
	}
	heading := label + " · #" + strconv.FormatInt(seq, 10)
	if kind != "" {
		heading += " · " + kind
	}
	if reply := int64(num(raw, "replyTo")); reply > 0 {
		heading += locales.Text(" · 回复 #") + strconv.FormatInt(reply, 10)
	}
	to := str(raw, "to")
	if to == "*" {
		to = locales.Text("全体")
	}
	entry["_blackboardKey"] = direction + "-" + strconv.FormatInt(seq, 10)
	entry["_blackboardHeading"] = heading
	entry["_blackboardRoute"] = str(raw, "from") + " → " + to
	if at := int64(num(raw, "at")); at > 0 {
		entry["_blackboardTime"] = time.UnixMilli(at).Format("15:04:05")
	}
	return entry
}

// Normalize only at event/snapshot/history ingress, never while drawing a card.
func normalizeSubagentBlackboard(row map[string]any) {
	if str(row, "role") != "subagent" {
		return
	}
	entries := make([]any, 0, backend.MaxSubagentBlackboardEvents)
	seen := make(map[string]bool)
	for _, raw := range list(row, "blackboardEvents") {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		entry := subagentBlackboardEntry(m)
		if entry == nil || seen[str(entry, "_blackboardKey")] {
			continue
		}
		seen[str(entry, "_blackboardKey")] = true
		entries = append(entries, entry)
	}
	sort.SliceStable(entries, func(i, j int) bool {
		a, b := entries[i].(map[string]any), entries[j].(map[string]any)
		if num(a, "at") != num(b, "at") {
			return num(a, "at") < num(b, "at")
		}
		return num(a, "seq") < num(b, "seq")
	})
	if len(entries) > backend.MaxSubagentBlackboardEvents {
		entries = append([]any(nil), entries[len(entries)-backend.MaxSubagentBlackboardEvents:]...)
	}
	if len(entries) > 0 {
		row["blackboardEvents"] = entries
	} else {
		delete(row, "blackboardEvents")
	}
	updateSubagentBlackboardLabel(row)
}

func updateSubagentBlackboardLabel(row map[string]any) {
	sent, received := max(0, int(num(row, "blackboardSent"))), max(0, int(num(row, "blackboardReceived")))
	row["blackboardSent"], row["blackboardReceived"] = sent, received
	if entries, _ := row["blackboardEvents"].([]any); sent+received > 0 || len(entries) > 0 {
		row["_blackboardLabel"] = fmt.Sprintf(locales.Text("黑板 · 收 %d / 发 %d"), received, sent)
	} else {
		delete(row, "_blackboardLabel")
	}
}

func applySubagentBlackboard(row, payload map[string]any) {
	for _, key := range [...]string{"blackboardSent", "blackboardReceived"} {
		row[key] = max(int(num(row, key)), int(num(payload, key)))
	}
	if raw, ok := payload["blackboardEvent"].(map[string]any); ok {
		entries, _ := row["blackboardEvents"].([]any)
		row["blackboardEvents"] = append(entries, raw)
		normalizeSubagentBlackboard(row)
	} else {
		updateSubagentBlackboardLabel(row)
	}
}

func mergeSubagentBlackboardRun(row map[string]any, run *backend.SubagentRun) {
	if run == nil || str(row, "role") != "subagent" || str(row, "subId") != run.ID {
		return
	}
	row["blackboardSent"] = max(int(num(row, "blackboardSent")), run.BlackboardSent)
	row["blackboardReceived"] = max(int(num(row, "blackboardReceived")), run.BlackboardReceived)
	entries, _ := row["blackboardEvents"].([]any)
	for _, event := range run.BlackboardEvents {
		entries = append(entries, map[string]any{
			"direction": event.Direction, "seq": event.Seq, "from": event.From, "to": event.To,
			"type": event.Type, "replyTo": event.ReplyTo, "body": event.Body, "at": event.At, "truncated": event.Truncated,
		})
	}
	row["blackboardEvents"] = entries
	normalizeSubagentBlackboard(row)
}

func (a *desktop) hasSubagentConversation(t *conversation, sid string) bool {
	if a.closing || t == nil || t.ID != sid {
		return false
	}
	for _, tab := range a.tabs {
		if tab == t {
			return true
		}
	}
	return false
}
