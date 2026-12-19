// SPDX-License-Identifier: GPL-3.0-only
package app

import "reflect"

// Outcome describes the requested operation; OK retains the legacy handler/error
// envelope. Structured failures keep their data for the model and UI to inspect.
type toolOutcomeState string

const (
	toolSucceeded toolOutcomeState = "succeeded"
	toolFailed    toolOutcomeState = "failed"
	toolPartial   toolOutcomeState = "partial"
	toolUnknown   toolOutcomeState = "unknown"
	toolCancelled toolOutcomeState = "cancelled"
	toolSkipped   toolOutcomeState = "skipped"
)

type toolOutcomeData interface{ toolOutcome() toolOutcomeState }

func (r toolResult) outcome() toolOutcomeState {
	if r.Outcome != "" {
		return r.Outcome
	}
	if !r.OK {
		switch r.ErrorCode {
		case "E_CANCELLED", "E_WAIT_CANCELLED", "E_ASK_CANCELLED":
			return toolCancelled
		case "E_DUPLICATE_TOOL_CALL":
			return toolSkipped
		case "E_SSH_RESULT_UNKNOWN":
			return toolUnknown
		}
		return toolFailed
	}
	if data, ok := r.Data.(toolOutcomeData); ok {
		// Handlers can return either values or pointers. A typed nil must never
		// count as success or panic while publishing the original error.
		v := reflect.ValueOf(data)
		if v.Kind() == reflect.Pointer && v.IsNil() {
			return toolUnknown
		}
		return data.toolOutcome()
	}
	return toolSucceeded
}

func finishToolResult(r toolResult) toolResult { r.Outcome = r.outcome(); return r }

func (s toolOutcomeState) displayStatus() string {
	switch s {
	case toolSucceeded:
		return "success"
	case toolCancelled, toolSkipped:
		return "cancelled"
	default:
		return "error"
	}
}

func (r CommandResult) toolOutcome() toolOutcomeState {
	switch {
	case r.RemoteExitUnconfirmed:
		return toolUnknown
	case r.Cancelled:
		return toolCancelled
	case r.TimedOut || r.ExitCode != 0:
		return toolFailed
	default:
		return toolSucceeded
	}
}

func (r HTTPRequestToolResult) toolOutcome() toolOutcomeState { return httpToolOutcome(r.Status) }
func (r WebFetchResult) toolOutcome() toolOutcomeState        { return httpToolOutcome(r.Status) }
func httpToolOutcome(status int) toolOutcomeState {
	if status >= 200 && status < 400 {
		return toolSucceeded
	}
	return toolFailed
}
func (r AgentDelegateResult) toolOutcome() toolOutcomeState {
	// A successful handoff or query is independent of the child's outcome.
	if r.Action != "" || r.Status == "queued" || r.Status == "waiting" || r.Status == "running" {
		return toolSucceeded
	}
	if r.Status == "failed" {
		return toolFailed
	}
	if r.Status == "cancelled" {
		return toolCancelled
	}
	if r.Status == "completed" && r.StopReason != "step_limit" {
		return toolSucceeded
	}
	return toolPartial
}
func batchToolOutcome(succeeded, failed int) toolOutcomeState {
	if failed == 0 {
		return toolSucceeded
	}
	if succeeded > 0 {
		return toolPartial
	}
	return toolFailed
}
func (r DeletePathsResult) toolOutcome() toolOutcomeState {
	return batchToolOutcome(r.DeletedCount+r.AbsentCount, r.FailedCount)
}
func (r RemoteTransferResult) toolOutcome() toolOutcomeState {
	return batchToolOutcome(r.FileCount, r.FailedCount+r.SkippedCount)
}
func (r BatchReadResult) toolOutcome() toolOutcomeState {
	failed := len(r.Missing)
	for _, f := range r.Files {
		if f.Error != "" {
			failed++
		}
	}
	return batchToolOutcome(len(r.Files)+len(r.Missing)-failed, failed)
}
