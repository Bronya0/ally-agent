package uikit

// 这一层是应用里所有非交互的骨架：卡片、分隔线、提示条、空状态、统计块。
//
// 它们只吃 ui.Theme 和调用方给的尺寸，不碰任何业务状态，所以任何页面
// （以及别的 Go 项目）都能直接用。尺寸由调用方传入：同一套组件在侧栏和
// 设置页需要的留白不一样，把它钉死在组件里只会逼调用点再改回去。

import (
	"math"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// 排版与间距档位。和 ControlHeight、Radius 一起构成这套组件的外部尺度。
// 字号只有这一份：desktop/theme.go 的 fs* 都指向这里。
const (
	FontDisplay     float32 = 28
	FontStat                = FontPageTitle
	FontPageTitle   float32 = 22
	FontHeadline            = FontHeading
	FontHeading     float32 = 18
	FontDialogTitle         = FontHeading
	FontGlyph       float32 = 16
	FontSubtitle    float32 = 15
	FontBody        float32 = 14
	FontSection             = FontBody
	FontSmall       float32 = 13
	FontTiny        float32 = 12
	FontCaption     float32 = 11
	FontMicro               = FontTiny

	GapTight   float32 = 4
	GapInline  float32 = 6
	GapField   float32 = 8
	GapSection float32 = 12
	PadRow     float32 = 8
	PadCard    float32 = 10
	PadForm    float32 = 20
	PadList    float32 = 16
	GapList    float32 = 10

	FormControlWidth float32 = 320
	FormLabelBasis   float32 = 260

	RadiusLarge          float32 = 16
	RadiusCard           float32 = 12
	RadiusSmall          float32 = 6
	CompactControlRadius         = RadiusSmall
)

var (
	faintInk     = style.LightDark(style.Hex("#8b929e"), style.Hex("#6f6f74"))
	secondaryInk = style.LightDark(builtinLightColors.Secondary, builtinDarkColors.Secondary)
)

// WarningInk returns the kit's warning color resolved for a concrete theme.
func WarningInk(t *ui.Theme) style.Color { return ToneColorForTheme(t, Warning) }

// FaintInk returns the quieter ink for a concrete theme.
func FaintInk(t *ui.Theme) style.Color { return t.Resolve(faintInk) }

// accentText keeps text legible on tinted surfaces in either appearance while
// the unmodified accent remains available for fills and graphical indicators.
func accentText(t *ui.Theme, accent style.Color) style.Color {
	if t.Dark {
		return accent.Mix(t.Text, 0.45)
	}
	return accent.Mix(t.Text, 0.25)
}

// ---- 文本 ----------------------------------------------------------------

// Label 是正文颜色的一行字。
func Label(s string) ui.Element {
	return ui.Text(s).Style(style.FontSize(FontBody))
}

// Muted 是比正文淡一档的说明文字。ink 传调用方的次要文字色：Theme.TextMuted
// 走占位淡色，不能再从它取次要文字（见 desktop/theme.go）。
func Muted(s string, size float32, ink ...style.Color) ui.Element {

	return ui.Text(s).Style(style.FontSize(size), style.TextColor(SecondaryInk(ink)))
}

// SecondaryInk prefers the host's ink. The fallback follows the native theme
// without taking a snapshot or using TextMuted (reserved for placeholders).
func SecondaryInk(ink []style.Color) style.Color {
	if len(ink) > 0 {
		return ink[0]
	}
	return secondaryInk
}

// SecondaryInkOf is for color calculations and other callers needing RGBA.
func SecondaryInkOf(t *ui.Theme, secondary ...style.Color) style.Color {
	return t.Resolve(SecondaryInk(secondary))
}

// SectionTitle 是小节标题：正文同级字号，加粗区分。
func SectionTitle(s string) ui.Element {
	return TitleText(s, TitleSection)
}

// ---- 骨架 ----------------------------------------------------------------

// StrokeSize snaps a positive thickness to whole device pixels before MyGo
// rounds the two edges independently. Use it for paint, not layout or pitch.
func StrokeSize(p *ui.Painter, dip float32) float32 {
	scale := p.Scale()
	return max(1, float32(math.RoundToEven(float64(dip*scale)))) / scale
}

func bottomRule(p *ui.Painter, r ui.Rect, color style.Color) {
	h := StrokeSize(p, 1)
	p.Fill(ui.Rect{X: r.X, Y: r.Y + r.H - h, W: r.W, H: h}, color, 0)
}

// Divider 是卡片之间、工具栏和内容之间的分隔线。
func Divider() {
	InlineDivider(style.Palette.Border).Style(style.Width(style.Fill))
}

// InlineDivider fills the free space beside a label without changing row height.
func InlineDivider(color style.Color) ui.Element {
	return ui.Box().Style(style.Height(1)).Draw(func(p *ui.Painter, r ui.Rect) {
		bottomRule(p, r, color)
	})
}

// Card 是统一的卡片：面板底色 + 一条跟分隔线同色的细边 + 卡片圆角。底色和
// 描边都走渐变动画，悬停或主题切换都不会硬跳。
func Card(key any, padding, radius float32, build func()) ui.Element {
	return cardSurface(key, padding, radius, GapField).Children(build)
}

func cardSurface(key any, padding, radius, gap float32) ui.Element {
	return ui.Column().Key(key).Style(style.Padding(padding), style.Gap(gap), style.Radius(radius),
		style.Background(style.Palette.Surface), style.BorderWidth(1), style.BorderColor(style.Palette.Border))
}

// FormCard groups related settings without inheriting the compact spacing of
// tool cards. MyGo draws the row dividers; the fields keep their natural height.
func FormCard(key any, title, note string, build func(), ink ...style.Color) ui.Element {
	return FormCardWithAction(key, title, note, nil, build, ink...)
}

// FormCardWithAction places an optional control at the top right of the heading.
func FormCardWithAction(key any, title, note string, action, build func(), ink ...style.Color) ui.Element {
	return Card(key, PadForm, RadiusCard, func() {
		caption := func() {
			ui.Text(title).Style(style.FontSize(FontSubtitle), style.FontWeight(600))
			FieldNote(note, ink...)
		}
		if action == nil {
			ui.Column().Key("heading").Style(style.Gap(GapTight)).Children(caption)
		} else {
			ui.Row().Key("heading-row").Style(style.MinWidth(0), style.Align(style.Start), style.Gap(GapSection)).Children(func() {
				ui.Column().Key("heading").Style(style.MinWidth(0), style.Grow(1), style.Gap(GapTight)).Children(caption)
				action()
			})
		}
		ui.Column().Key("fields").Style(style.Gap(0)).Dividers(style.Rule{Width: 1, Color: style.Palette.Border}).Children(build)
	}).Style(style.MinWidth(0), style.NoShrink(true), style.Gap(GapSection)).Role(ui.RoleGroup).Label(title)
}

// FormRow keeps the explanation and the control in separate columns. Wrapping
// uses the actual parent width, not the window width (which includes sidebars).
// The label and control stay under the same keyed parents across a wrap, so
// resizing does not discard a numeric edit, selection or keyboard focus.
func FormRow(key any, title, note string, controlWidth float32, build func() ui.Element, ink ...style.Color) ui.Element {
	var caption, control ui.Element
	ui.Row().Key(key).Style(style.MinWidth(0), style.NoShrink(true), style.Wrap(true), style.Align(style.Center), style.GapX(GapSection*2), style.GapY(GapField), style.Padding(GapSection, 0, GapSection, 0)).Children(func() {
		ui.Column().Key("caption").Style(style.Basis(FormLabelBasis), style.Grow(1), style.MinWidth(0), style.Gap(GapTight)).Children(func() {
			caption = ui.Text(title).Style(style.FontSize(FontBody), style.FontWeight(500), style.AlignSelf(style.Start))
			FieldNote(note, ink...)
		})
		width := LayoutWidth()
		ui.Column().Key("control").Style(style.Width(controlWidth), style.MaxWidth(style.Percent(100)), style.MinWidth(0), style.NoShrink(true),
			style.Dynamic(func() style.Attr {
				if width() < FormLabelBasis+2*GapSection+controlWidth {
					return style.Align(style.Start)
				}
				return style.Align(style.End)
			})).Children(func() {
			control = build()
		})
	})
	return control.LabelledBy(caption).Description(note)
}

// InlineField keeps a caption and its control together in a wrapping toolbar.
// A very narrow parent can wrap the pair internally without moving focus.
func InlineField(key any, title string, build func() ui.Element) ui.Element {
	var control ui.Element
	ui.Row().Key(key).Style(style.Align(style.Center), style.Wrap(true), style.Gap(GapTight),
		style.MaxWidth(style.Percent(100)), style.NoShrink(true)).Children(func() {
		caption := ui.Text(title).Style(style.FontSize(FontBody), style.FontWeight(500))
		control = build().LabelledBy(caption)
	})
	return control
}

// RowCard 是可悬停高亮的列表行卡片。
func RowCard(key any, padding, radius float32, build func()) ui.Element {
	return cardSurface(key, padding, radius, GapInline).Style(style.Hover(style.Background(style.Palette.SurfaceHover))).Children(build)
}

// HoverRow 只给已经自己排好版的行上底色，不动它的内边距和高度。
func HoverRow(e ui.Element, selected bool) ui.Element {
	fill := style.Transparent
	if selected {
		fill = style.Palette.SurfaceHover
	}
	return e.Style(style.Background(fill), style.Hover(style.Background(style.Palette.SurfaceHover)))
}

// SelectableRow 是带悬停和选中态的单行。
func SelectableRow(key any, selected bool, height, padding, radius float32, build func()) ui.Element {
	e := ui.Row().Key(key).Style(style.Height(height), style.Padding(0, padding), style.Gap(GapField), style.Radius(radius), style.Align(style.Center))
	HoverRow(e, selected)
	return e.Children(build)
}

// ---- 页头与小节 ----------------------------------------------------------

// PageHeader places actions beside the title, wrapping on narrow panels.
func PageHeader(title, subtitle string, actions func()) {
	pageHeading(PanelPageOptions{Title: title, Subtitle: subtitle, HeaderActions: actions})
}

func pageHeading(o PanelPageOptions) {
	ui.Column().Style(style.Gap(GapField), style.NoShrink(true)).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Wrap(true), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(GapField)).Children(func() {
			// Keep short titles intact. Move actions to the next line before
			// squeezing a heading and its count down to one glyph per line.
			ui.Row().Style(style.MaxWidth(style.Percent(100)), style.NoShrink(true), style.Gap(GapField), style.Align(style.Center)).Children(func() {
				if o.Icon != nil {
					IconTile(o.Icon, 38)
				}
				ui.Text(o.Title).Style(style.FontSize(FontPageTitle), style.FontWeight(600))
				if o.Accessory != nil {
					o.Accessory()
				}
			})
			if o.HeaderActions != nil {
				ui.Row().Style(style.MaxWidth(style.Percent(100)), style.Wrap(true), style.Align(style.Center), style.Gap(GapField)).Children(o.HeaderActions)
			}
		})
		if o.Subtitle != "" {
			Muted(o.Subtitle, FontSmall).Style(style.LineHeight(1.5))
		}
	})
}

// IconTile uses the host glyph and theme accent for a section or empty state.
func IconTile(icon *ui.SVG, side float32) ui.Element {
	return ui.Box().Style(style.NoShrink(true), style.Width(side), style.Height(side), style.Radius(side*0.29),
		style.Align(style.Center), style.Justify(style.Center), style.Background(style.Palette.Accent.Alpha(0.11))).Children(func() {
		ui.Icon(icon).Style(style.Width(side*0.56), style.Height(side*0.56), style.TextColor(style.Palette.Accent))
	})
}

// SectionHeader 是小节标题，右边一组操作。
func SectionHeader(title string, actions func()) {
	ui.Row().Style(style.Align(style.Center)).Children(func() {
		SectionTitle(title)
		ui.Spacer()

		if actions != nil {
			ui.Row().Style(style.Gap(GapInline), style.Align(style.Center)).Children(actions)
		}
	})
}

// EmptyState keeps compact empty content suitable for dialogs and side panes.
func EmptyState(title, detail string, ink ...style.Color) {
	EmptyPanel(nil, title, detail, nil, ink...)
}

// EmptyPanel can fill a fixed page or sit inside a scrolling collection.
func EmptyPanel(icon *ui.SVG, title, detail string, actions func(), ink ...style.Color) ui.Element {
	panel := ui.Column().Style(style.Width(style.Fill), style.Grow(1), style.Align(style.Center), style.Justify(style.Center), style.Gap(GapField))
	if icon != nil {
		panel.Style(style.Padding(32, GapSection), style.MinHeight(244))
	}
	return panel.Children(func() {
		if icon != nil {
			IconTile(icon, 52).Style(style.Margin(0, 0, GapField))
		}
		ui.Text(title).Style(style.FontSize(FontSubtitle), style.FontWeight(600), style.TextAlign(style.Center), style.MaxWidth(style.Percent(100)))
		if detail != "" {
			Muted(detail, FontSmall, ink...).Style(style.TextAlign(style.Center), style.MaxWidth(440), style.LineHeight(1.55))
		}
		if actions != nil {
			ui.Row().Style(style.Gap(GapField), style.Margin(GapField, 0, 0), style.MaxWidth(style.Percent(100)), style.Wrap(true), style.Justify(style.Center)).Children(actions)
		}
	})
}

// BusyRow 是一个转圈加一行说明。
func BusyRow(s string, ink ...style.Color) {
	ui.Row().Style(style.Gap(GapField), style.Align(style.Center)).Children(func() {
		ui.Spinner().Style(style.Width(14), style.Height(14))
		Muted(s, FontSmall, ink...)
	})
}

// ---- 提示条 --------------------------------------------------------------

// NoticeTone 是提示条的语气。
type NoticeTone int

const (
	NoticeNeutral NoticeTone = iota
	NoticeInfo
	NoticeOK
	NoticeWarn
	NoticeDanger
)

// Notice 用背景和文字颜色表达提示语气，不加左侧竖线。message 为空时不绘制，
// 这样调用点可以无条件调用它。
func Notice(tone NoticeTone, message string, ink ...style.Color) {
	if message == "" {
		return
	}
	fg, fill := SecondaryInk(ink), style.Palette.SurfaceHover
	switch tone {
	case NoticeInfo:
		fg, fill = style.Palette.Accent, style.Palette.Accent.Alpha(0.10)
	case NoticeOK:
		fg, fill = style.Palette.Success, style.Palette.Success.Alpha(0.10)
	case NoticeWarn:
		fg, fill = warningTone, warningTone.Alpha(0.10)
	case NoticeDanger:
		fg, fill = style.Palette.Danger, style.Palette.Danger.Alpha(0.10)
	}
	row := ui.Row().Style(style.Width(style.Fill), style.Padding(7, 10), style.Gap(GapField), style.Radius(RadiusSmall), style.Background(fill))
	row.Children(func() {
		if tone == NoticeDanger {
			ErrorText(message)
			return
		}

		ui.Text(message).Style(style.FontSize(FontSmall), style.TextColor(fg), style.LineHeight(1.5))
	})
}

// ErrorText is the shared one-line error presentation. Normalize only this
// display string; callers retain the original diagnostics and model context.
func ErrorText(message string, ink ...style.Color) ui.Element {
	c := ui.Current()
	color := style.Palette.Danger
	if len(ink) > 0 {
		color = ink[0]
	}
	shown := strings.Join(strings.Fields(message), " ")
	text := ui.Text(shown).Style(style.FontSize(FontSmall), style.TextColor(color), style.Width(style.Fill), style.MinWidth(0), style.SingleLine(true)).Selectable()
	OverflowTooltip(text, shown, message)
	ContextMenu(text, func(menu *ui.Menu) {
		menu.Item(kitText("复制错误全文")).OnClick(func() {
			c.WriteClipboard(message)
		})
	})
	return text
}

// InlineError 是一行红字，用于表单字段下面。
func InlineError(id, message string) {
	if message == "" {
		return
	}

	ErrorText(message).Key(id)
}

// ---- 统计块 --------------------------------------------------------------

// StatCard 是一个数字加一行说明的统计块。
func StatCard(key any, title, big, detail string, padding, radius float32, ink ...style.Color) ui.Element {
	return Card(key, padding, radius, func() {
		Muted(title, FontSmall, ink...)
		ui.Text(big).Style(style.FontSize(FontStat), style.FontWeight(style.Bold))
		if detail != "" {

			ui.Text(detail).Style(style.FontSize(FontTiny), style.TextColor(SecondaryInk(ink)))
		}
	})
}

// KV 是一行「名：值」，名字淡、值正常。
func KV(key, value string, ink ...style.Color) {
	ui.Row().Style(style.Gap(GapField), style.Align(style.Center)).Children(func() {

		ui.Text(key).Style(style.FontSize(FontSmall), style.TextColor(SecondaryInk(ink)))
		ui.Text(value).Style(style.FontSize(FontSmall))
	})
}

// KeyValueRow is a selectable value next to a fixed-width label. Use the
// ordinary KV for an intrinsic label.
func KeyValueRow(key, value string, labelWidth float32, ink ...style.Color) {
	ui.Row().Style(style.Gap(GapField)).Children(func() {
		ui.Box().Style(style.Width(labelWidth)).Children(func() {
			ui.Text(key).Style(style.FontSize(FontSmall), style.TextColor(SecondaryInk(ink)))
		})
		ui.Text(value).Style(style.FontSize(FontSmall)).Selectable()
	})
}
