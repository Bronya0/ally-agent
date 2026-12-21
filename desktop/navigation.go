// SPDX-License-Identifier: GPL-3.0-only
package desktop

// This file owns navigation chrome: title-bar controls, sidebar entries and
// workspace tabs. They all share one active treatment (accent tint + accent
// ink), one hover tint and the same fade, so a page never assembles its own
// selected state.

import (
	"ally-dev/desktop/uikit"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The application supplies its assets and route callbacks; UIKit owns the
// native title-bar and navigation geometry and states.
func windowButton(id, tip, icon string, background s.Color, close bool, action func(), ink ...s.Color) ui.Element {
	return uikit.CaptionButton(id, tip, iconImage(icon), background, close, action, ink...)
}

func navItem(id, label, iconName string, expanded, active bool, trailing func(), ink ...s.Color) ui.Element {
	return uikit.NavItem(id, label, uikit.NavItemOptions{Expanded: expanded, Active: active, Icon: iconImage(iconName), Trailing: trailing, Secondary: ink})
}

func navItemOn(b ui.Element, label, iconName string, expanded, active bool, trailing func(), ink ...s.Color) ui.Element {
	return uikit.NavItemOn(b, label, uikit.NavItemOptions{Expanded: expanded, Active: active, Icon: iconImage(iconName), Trailing: trailing, Secondary: ink})
}

// railGutter keeps the expanded rail's content on the column the collapsed
// badges draw their icons in: a badge centres a 20 icon at 12 from the rail's
// edge (2 padding + 4 for the 32 square inside 40 + 6 half of the icon), and the
// expanded rail's own 6 padding leaves 6 to add.
const railGutter = uikit.NavInset

// railContentInset is the rail's content column. It no longer depends on the
// rail's width: extra room belongs on the right, and a left inset that grew with
// it moved the icons out of the column the collapsed rail draws them in.
func railContentInset() float32 { return railGutter }
