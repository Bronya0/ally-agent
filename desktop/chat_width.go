// SPDX-License-Identifier: GPL-3.0-only
package desktop

// Conversation width follows its actual pane in logical DIPs, independent of
// monitor resolution, backing scale, sidebar, explorer or editor split.
const (
	chatContentRatio          = 0.68 // DSH defaults to 0.64, 680–920 px.
	chatContentMin    float32 = 704
	chatContentMax    float32 = 980
	chatComposerExtra float32 = 32
)

// This is a maximum, not a minimum layout constraint: Fill and the scroller's
// gutters allow the column to shrink below the cap in a narrow split.
func chatContentWidth(paneWidth float32) float32 {
	return min(chatContentMax, max(chatContentMin, paneWidth*chatContentRatio))
}

// The input is slightly wider than the body. Its existing outer padding is
// included here so the actual input surface is body cap + 32 DIPs.
func chatComposerMaxWidth(paneWidth float32) float32 {
	return chatContentWidth(paneWidth) + chatComposerExtra + 2*composerSideInset
}
