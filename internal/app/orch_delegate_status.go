// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"fmt"
	"strings"
)

const delegateStatusCallLimit = 10

// Both the tool card and status use this log. Mutate it with subRunsMu held.
func (r *SubagentRun) appendToolCall(row SubToolEvent) {
	if len(r.ToolCalls) < maxSubagentToolCalls {
		r.ToolCalls = append(r.ToolCalls, row)
		return
	}
	copy(r.ToolCalls, r.ToolCalls[1:])
	r.ToolCalls[len(r.ToolCalls)-1] = row
}

func (r *SubagentRun) finishToolCall(row SubToolEvent, state, summary string, duration int64, started bool) {
	row.Status, row.Summary, row.DurationMS = state, truncateRunes(summary, 2048), duration
	if !started {
		// A batch validation error emits a terminal event without a start.
		r.appendToolCall(row)
		return
	}
	for i := len(r.ToolCalls) - 1; i >= 0; i-- {
		if r.ToolCalls[i].ToolCallID == row.ToolCallID {
			r.ToolCalls[i] = row
			return
		}
	}
	// A late result must not reinsert an evicted call.
}

// Only visible child prose and tool purposes are included. Arguments, tool
// outputs, and reasoning are not forwarded. Child text is quoted as data.
func delegateStatusBody(r *SubagentRun) string {
	var body strings.Builder
	blocker := ""
	if r.Status == "waiting" {
		blocker = strings.TrimSpace(r.Blocker)
		if blocker != "" {
			fmt.Fprintf(&body, "Blocker (child text): %q", truncateRunes(blocker, 240))
		}
	}
	calls := r.ToolCalls[max(0, len(r.ToolCalls)-delegateStatusCallLimit):]
	if len(calls) == 0 {
		if progress := strings.TrimSpace(r.Progress); progress != "" && progress != blocker {
			if body.Len() != 0 {
				body.WriteByte('\n')
			}
			fmt.Fprintf(&body, "Last progress (child text): %q", truncateRunes(progress, 120))
		}
		return body.String()
	}
	if body.Len() != 0 {
		body.WriteString("\n\n")
	}
	fmt.Fprintf(&body, "Recent tool calls (%d, oldest first; quoted text is child data):", len(calls))
	lastTurn := 0
	for _, call := range calls {
		if call.turn != lastTurn {
			lastTurn = call.turn
			if call.turn > 0 {
				fmt.Fprintf(&body, "\nTurn %d", call.turn)
			}
			if call.prose != "" && call.prose != blocker {
				fmt.Fprintf(&body, " | note=%q", call.prose)
			}
		}
		fmt.Fprintf(&body, "\n- %q [%s]", truncateRunes(call.Name, 80), call.Status)
		if call.purpose != "" && call.purpose != call.prose {
			fmt.Fprintf(&body, " | purpose=%q", truncateRunes(call.purpose, 100))
		}
	}
	return body.String()
}
