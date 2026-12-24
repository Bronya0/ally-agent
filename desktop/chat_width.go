// SPDX-License-Identifier: GPL-3.0-only
package desktop

// The body, input and all adjacent controls share one centered content lane,
// measured in logical DIPs after the sidebar and editor/explorer splits.
const (
	chatContentRatio         = 0.68
	chatContentMin   float32 = 736
	chatContentMax   float32 = 1012
)

// Keep the established input width, but no longer inset the transcript from
// it. This is a maximum only; a narrow pane can shrink below the cap.
func chatContentWidth(paneWidth float32) float32 {
	return min(chatContentMax, max(chatContentMin, paneWidth*chatContentRatio+32))
}

// Padded controls use the same actual surface width as the transcript rows.
func chatLaneOuterWidth(paneWidth float32) float32 {
	return chatContentWidth(paneWidth) + 2*composerSideInset
}
