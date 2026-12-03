// SPDX-License-Identifier: GPL-3.0-only
package desktop

import "testing"

func TestRetryEventStatusReplacedWithEachAttempt(t *testing.T) {
	conv := &conversation{ID: "retry", Busy: true}
	a := &desktop{tabs: []*conversation{conv}}
	a.applyEvent("run:retry", map[string]any{"sessionId": conv.ID, "attempt": 1, "maxAttempts": 2, "httpStatus": 429, "error": "rate limit"})
	if got := conv.uiState().Retry; got == nil || got.HTTPStatus != 429 {
		t.Fatalf("retry status = %+v, want 429", got)
	}
	a.applyEvent("run:retry", map[string]any{"sessionId": conv.ID, "attempt": 2, "maxAttempts": 2, "error": "connection reset"})
	if got := conv.uiState().Retry; got == nil || got.HTTPStatus != 0 {
		t.Fatalf("retry status = %+v, want no HTTP status", got)
	}
}
