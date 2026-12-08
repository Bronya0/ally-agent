// SPDX-License-Identifier: GPL-3.0-only
package desktop

import ()

// The market menu button shows its label once. The chevron helper used to draw
// the label in a row of its own inside the button as well, which showed it twice
// on the skills and MCP pages: 市场 市场 ⌄. disclosure() now builds the button,
// so a caller has no children hook to draw the label into.
