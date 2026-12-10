// SPDX-License-Identifier: GPL-3.0-only
package desktop

// This file is the single source of truth for pressable surfaces. Pages call
// flat / primary / dangerButton / ghost / iconAction and never restyle
// ui.Button(Base) themselves, so height, radius, hairline border, hover, press
// and disabled treatment stay identical everywhere.

import (
	"ally-dev/desktop/uikit"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// buttonKind selects the visual weight of a button.
type buttonKind int

const (
	btnSecondary buttonKind = iota // surface fill + hairline border: 编辑 / 取消
	btnPrimary                     // accent fill: 保存 / 确认
	btnDanger                      // danger label with a tinted border: 删除
	btnGhost                       // chrome on hover only: composer tools
)

// Button metrics moved to the kit with the implementation; buttonKind stays here
// because the call sites read as words (flat / primary / dangerButton), not as
// the kit's variant constants.

// button builds every labelled button in the app.
func button(key any, label string, kind buttonKind, small bool, icon string) ui.Element {
	e, _ := buttonParts(key, label, kind, small, icon)
	return e
}

// iconImage 把图标名解析成可绘制的图像。uikit 不认识这个应用的图标表，
// 所以名字到图像的映射留在这里。
func iconImage(name string) *ui.SVG {
	if name == "" {
		return nil
	}
	if original := originalRailIcons[name]; original != nil {
		return original
	}
	return icons[name]
}

func uikitVariant(kind buttonKind) uikit.ButtonVariant {
	switch kind {
	case btnPrimary:
		return uikit.ButtonPrimary
	case btnDanger:
		return uikit.ButtonDanger
	case btnGhost:
		return uikit.ButtonGhost
	}
	return uikit.ButtonSecondary
}

// buttonParts builds that same button and also hands back its label, for the few
// callers whose label colour is not the button's own (the context meter turns
// amber and red as the model window fills).
func buttonParts(key any, label string, kind buttonKind, small bool, icon string) (ui.Element, ui.Element) {
	return uikit.Button(key, label, uikitVariant(kind), small, iconImage(icon))
}

func buttonWithState(label string, kind buttonKind, loading, disabled bool) ui.Element {
	e, _ := uikit.ButtonWithOptions(nil, label, uikitVariant(kind), false, nil, uikit.ActionOptions{
		Loading:        loading,
		LoadingOverlay: true,
		Disabled:       disabled,
	})
	return e
}

func busyButtonWhen(label string, kind buttonKind, loading, disabled func() bool) ui.Element {
	e, _ := uikit.ButtonWithOptions(nil, label, uikitVariant(kind), false, nil, uikit.ActionOptions{
		LoadingWhen: loading, DisabledWhen: disabled,
	})
	return e
}

func cardFlatBusyWhen(label string, loading, disabled func() bool) ui.Element {
	return uikit.Action(label, uikit.ActionOptions{Style: uikit.Quaternary, Small: true,
		LoadingWhen: loading, DisabledWhen: disabled}).Key("card-action-" + label)
}

func flatBusy(label string, loading, disabled bool) ui.Element {
	return buttonWithState(label, btnSecondary, loading, disabled)
}

func primaryBusy(label string, loading, disabled bool) ui.Element {
	return buttonWithState(label, btnPrimary, loading, disabled)
}

// iconTone picks how loud a square, label-less button may get.
type iconTone int

const (
	iconQuiet    iconTone = iota // muted at rest, text on hover
	iconNormal                   // text at rest
	iconDanger                   // muted at rest, danger on hover
	iconAccent                   // half accent at rest, full accent on hover: a control whose meaning is the accent
	iconAccentOn                 // full accent at rest: the same control, engaged
)

// iconButtonMinHit 是可点图标方块的下限。紧凑行里的删除、关闭按钮按 18、20 DIP
// 画出来只有一丁点点得中；命中区补到 22，画出来的图标仍是原来的 size*0.62。
const iconButtonMinHit float32 = 22

// iconButtonSized is the only icon-button factory: same hover fill, radius and
// fade as `button`, at whatever square size the owner needs.
func iconButtonSized(id, tip, name string, size float32, tone iconTone, fn func()) ui.Element {
	if size < iconButtonMinHit {
		return uikit.IconButtonSized(id, tip, iconImage(name), iconButtonMinHit, size*uikit.IconGlyphScale, uikitTone(tone), fn)
	}
	return uikit.IconButton(id, tip, iconImage(name), size, uikitTone(tone), fn)
}

// tightIconAction 用调用方给的方块尺寸画图标，不走 iconButtonMinHit 的命中区
// 兜底。只给行内、悬停才露面、每帧都要把宽度让给标题的次要操作用：那些位置的
// 方块本身就是留白，22 DIP 的命中区等于永久吃掉四个字。
func tightIconAction(id, tip, name string, size float32, fn func()) ui.Element {
	return tightIconActionTone(id, tip, name, size, iconNormal, fn)
}

func tightDangerIconAction(id, tip, name string, size float32, fn func()) ui.Element {
	return tightIconActionTone(id, tip, name, size, iconDanger, fn)
}

func tightIconActionTone(id, tip, name string, size float32, tone iconTone, fn func()) ui.Element {
	return uikit.IconButtonSized(id, tip, iconImage(name), size, size*uikit.IconGlyphScale, uikitTone(tone), fn)
}

func uikitTone(tone iconTone) uikit.IconTone {
	switch tone {
	case iconNormal:
		return uikit.IconNormal
	case iconDanger:
		return uikit.IconDanger
	case iconAccent:
		return uikit.IconAccent
	case iconAccentOn:
		return uikit.IconAccentOn
	}
	return uikit.IconQuiet
}

// addButton is the app's one "add" affordance: the header's add-workspace, both
// rail adds, the composer's new session and the explorer's new file all call it,
// so "＋" looks the same anywhere. It is a bare glyph — no fill, edge, gradient or
// lift — because a chip painted onto the chrome outweighs an "add" and reads as a
// box around the icon; only the stroke carries the state, and it holds the full
// accent at rest (a washed-out tint disappeared next to the rest of the chrome)
// before brightening under the pointer.
func addButton(id, tip, name string, size float32, fn func()) ui.Element {
	b := addButtonOn(ui.ButtonBase().Key(id), tip, name, size)
	if fn != nil {
		b.OnClick(fn)
	}
	return b
}

func addButtonOn(trigger ui.Element, tip, name string, size float32) ui.Element {

	b := uikit.Tooltip(trigger.Style(s.Width(size), s.Height(size)).Style(s.Align(s.Center), s.Justify(s.Center)).Style(s.Radius(radiusControl)).
		Label(tip), tip).Style(s.Cursor(s.CursorPointer))
	ink := s.Palette.Accent
	b.Style(s.Background(s.Transparent), s.TextColor(ink), s.Hover(s.TextColor(s.Palette.AccentHover)), s.Disabled(s.Opacity(0.45)))
	return b.Children(func() {

		iconGlyph(name, size*0.6)
	})
}
