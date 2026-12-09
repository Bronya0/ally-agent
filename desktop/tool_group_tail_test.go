// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"testing"
	"time"

	"ally-dev/desktop/uikit"
)

// The header is a fixed queue: the entry past the visible four waits at no
// width. A newer call closes that width while opening its own, so the oldest
// is pushed out under the row's edge instead of vanishing as a block.
// A burst of calls can turn a slot into the tail while it is still opening. It
// closes from the share it had by then, instead of growing to full width first.
func TestHeaderPushTurnsAroundMidOpen(t *testing.T) {
	start := time.Now()
	p := headerPush{width: 80, from: 0, to: 1, start: start, moving: true}
	mid := p.progress(start.Add(100 * time.Millisecond))
	if mid <= 0.05 || mid >= 0.95 {
		t.Fatalf("mid-open share: %v", mid)
	}
	p.startClose(start.Add(100*time.Millisecond), 0)
	if p.to != 0 || !p.moving {
		t.Fatalf("the slot did not start closing: %+v", p)
	}
	if got := p.progress(start.Add(100 * time.Millisecond)); got != mid {
		t.Fatalf("closing began at %v, not at the open share %v", got, mid)
	}
	if got := p.progress(start.Add(100*time.Millisecond + uikit.PushDuration/2)); got >= mid {
		t.Fatalf("the slot grew while closing: %v then %v", mid, got)
	}
	if got := p.progress(start.Add(100*time.Millisecond + uikit.PushDuration)); got != 0 {
		t.Fatalf("the slot did not close: %v", got)
	}
	// A listed slot closes from the width it already laid out.
	listed := headerPush{from: 1, to: 1}
	listed.startClose(start, 80)
	if listed.width != 80 || listed.from != 1 || listed.to != 0 {
		t.Fatalf("a listed slot closed from %+v", listed)
	}
}
