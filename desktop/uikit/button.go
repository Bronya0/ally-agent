package uikit

// 按钮层：应用里所有可点的方块都从这里出。
//
// 一个按钮的样子只在三种状态下变化——静止、悬停、按下，加一个禁用态，其它
// 什么都不做。调用点只说明"这是什么语气"，不碰颜色和间距，这样换主题或调整
// 描边只需要改这一处。

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// ButtonVariant 是按钮的语气。
type ButtonVariant int

const (
	// ButtonSecondary 兼容旧调用：中性次次要按钮。
	ButtonSecondary ButtonVariant = iota
	// ButtonPrimary 使用主题色实底按钮。
	ButtonPrimary
	// ButtonDanger 使用危险色次要按钮。
	ButtonDanger
	// ButtonGhost 平时只有字，悬停才浮出底色。
	ButtonGhost
)

// ButtonHeight 对齐输入框高度，ButtonHeightSmall 用于列表行和工具栏。
const (
	ButtonHeight      float32 = ControlHeight
	ButtonHeightSmall float32 = 28
	ButtonFont                = FontSmall
	ButtonFontSmall           = FontTiny
	ButtonPadX        float32 = 12
	ButtonPadXSmall   float32 = 8
)

// Button 是带字按钮的唯一工厂。第二个返回值是标签元素，给那些标签颜色不
// 走按钮本身配色的调用点（上下文用量条会随窗口填充度转黄、转红）。
//
// 图标可为 nil；有图标时画在标签前面，跟着文字一起变色。
func Button(key any, label string, variant ButtonVariant, small bool, icon *ui.SVG) (ui.Element, ui.Element) {
	return ButtonWithOptions(key, label, variant, small, icon, ActionOptions{})
}

// ButtonWithOptions preserves Button's app-wide styles while adding states
// such as loading and disabled without each page composing its own control.
func ButtonWithOptions(key any, label string, variant ButtonVariant, small bool, icon *ui.SVG, options ActionOptions) (ui.Element, ui.Element) {
	b := ui.ButtonBase()
	if key != nil {
		b.Key(key)
	}
	return ButtonOn(b, label, variant, small, icon, options)
}

// ButtonOn shares Button's chrome with controls that own their trigger.
func ButtonOn(trigger ui.Element, label string, variant ButtonVariant, small bool, icon *ui.SVG, options ActionOptions) (ui.Element, ui.Element) {
	o := options
	o.Style = Tertiary
	o.Small = small
	o.Icon = icon
	switch variant {
	case ButtonPrimary:
		o.Style = Solid
		o.Tone = Primary
	case ButtonDanger:
		o.Style = Secondary
		o.Tone = Error
	case ButtonGhost:
		o.Style = Quaternary
	}
	b, text := actionPartsOn(trigger, label, o)
	return b, text
}

// IconTone 决定一个无字方块按钮能有多响。
type IconTone int

const (
	// IconQuiet 静止时淡，悬停转正文色。
	IconQuiet IconTone = iota
	// IconNormal 静止就是正文色。
	IconNormal
	// IconDanger 静止淡，悬停转红。
	IconDanger
	// IconAccent 静止使用较轻但清晰的主题色，悬停满主题色。
	IconAccent
	// IconAccentOn 静止就是满主题色：同一个控件的"已开启"。
	IconAccentOn
)

// IconGlyphScale 是图标在 IconButton 方块里的占比。命中区需要比视觉尺寸大时，
// 用 IconButtonSized 把这个比例套在原尺寸上，图标才不会被连带放大。
const IconGlyphScale float32 = 0.62

// IconButton 是唯一无字方块按钮工厂：和 Button 同一套圆角、悬停反馈和
// 图标缩放比例，尺寸由调用方定。
func IconButton(id, tip string, icon *ui.SVG, size float32, tone IconTone, fn func(), ink ...s.Color) ui.Element {
	return IconButtonSized(id, tip, icon, max(size, IconButtonMinHit), size*IconGlyphScale, tone, fn, ink...)
}

// IconButtonSized 把命中方块和画出来的图标分开传：紧凑工具条上的关闭按钮要有
// ≥24 DIP 的命中区，图标却仍该是原来的 11 DIP。
func IconButtonSized(id, tip string, icon *ui.SVG, size, glyph float32, tone IconTone, fn func(), ink ...s.Color) ui.Element {
	return IconButtonOn(ui.ButtonBase().Key(id).OnClick(fn), tip, icon, size, glyph, tone, ink...)
}

// IconButtonOn draws the same glyph and chrome on a MenuBase trigger.
func IconButtonOn(trigger ui.Element, tip string, icon *ui.SVG, size, glyph float32, tone IconTone, ink ...s.Color) ui.Element {
	b := Tooltip(trigger.Style(s.Width(size), s.Height(size)).Style(s.Align(s.Center), s.Justify(s.Center)).Style(s.Radius(RadiusSmall)).Label(tip), tip).Style(s.Cursor(s.CursorPointer))
	b.Style(IconButtonTone(tone, ink...))
	if icon != nil {
		b.Children(func() { ui.Icon(icon).Style(s.Width(glyph), s.Height(glyph)) })
	}
	return b
}

// IconButtonTone lets a retained toggle change its emphasis without losing focus.
func IconButtonTone(tone IconTone, ink ...s.Color) s.Attr {
	muted := SecondaryInk(ink)
	color, hoverColor := muted, s.Palette.Text
	fill, hoverFill := s.Transparent, s.Palette.SurfaceHover
	switch tone {
	case IconNormal:
		color, hoverColor = s.Palette.Text, s.Palette.Text
	case IconDanger:
		color, hoverColor = muted, s.Palette.Danger
		hoverFill = s.Palette.Danger.Alpha(0.14)
	case IconAccent:
		color, hoverColor, hoverFill = s.Palette.Accent.Alpha(0.78), s.Palette.Accent, s.Transparent
	case IconAccentOn:
		color, hoverColor, hoverFill = s.Palette.Accent, s.Palette.AccentHover, s.Transparent
	}
	return s.Of(s.Background(fill), s.TextColor(color), s.Hover(s.Background(hoverFill), s.TextColor(hoverColor)), s.Pressed(s.Background(hoverFill), s.TextColor(hoverColor)))
}

// IconButtonMinHit is the default minimum target for small icon actions. A
// caller needing a genuinely tight action can use IconButtonSized directly.
const IconButtonMinHit float32 = 24

// AddIconButtonOn styles a bare accent glyph on an existing framework-owned
// trigger (for example an add menu). Its glyph remains separate from its hit area.
func AddIconButtonOn(trigger ui.Element, label string, icon *ui.SVG, size float32) ui.Element {
	b := Tooltip(trigger.Style(s.Width(size), s.Height(size), s.Align(s.Center), s.Justify(s.Center),
		s.Radius(CompactControlRadius)).Label(label), label).Style(s.Cursor(s.CursorPointer))
	b.Style(s.Background(s.Transparent), s.TextColor(s.Palette.Accent), s.Hover(s.TextColor(s.Palette.AccentHover)), s.Disabled(s.Opacity(0.45)))
	if icon != nil {
		b.Children(func() { ui.Icon(icon).Style(s.Width(size*0.6), s.Height(size*0.6)) })
	}
	return b
}

// DisclosureActionOn keeps one label and a trailing state glyph on the native
// trigger. The glyph builder may observe a disclosure's open signal.
func DisclosureActionOn(trigger ui.Element, label string, quiet bool, glyph func()) ui.Element {
	if quiet {
		trigger = ActionOn(trigger, label, ActionOptions{Style: Quaternary, Small: true})
	} else {
		trigger, _ = ButtonOn(trigger, label, ButtonSecondary, false, nil, ActionOptions{})
	}
	if glyph != nil {
		trigger.Children(glyph)
	}
	return trigger
}
