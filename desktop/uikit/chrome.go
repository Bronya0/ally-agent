package uikit

// 这一层是应用里所有非交互的骨架：卡片、分隔线、提示条、空状态、统计块。
//
// 它们只吃 ui.Theme 和调用方给的尺寸，不碰任何业务状态，所以任何页面
// （以及别的 Go 项目）都能直接用。尺寸由调用方传入：同一套组件在侧栏和
// 设置页需要的留白不一样，把它钉死在组件里只会逼调用点再改回去。

import (
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// 排版与间距档位。和 ControlHeight、Radius 一起构成这套组件的外部尺度。
// 字号只有这一份：desktop/theme.go 的 fs* 都指向这里。
const (
	FontDisplay     float32 = 28
	FontStat        float32 = 22
	FontPageTitle   float32 = 20
	FontHeadline    float32 = 19
	FontHeading     float32 = 18
	FontDialogTitle float32 = 17
	FontGlyph       float32 = 16
	FontSubtitle    float32 = 15
	FontBody        float32 = 14
	FontSection     float32 = 13
	FontSmall       float32 = 13
	FontTiny        float32 = 12
	FontCaption     float32 = 11
	FontMicro       float32 = 10

	GapTight   float32 = 4
	GapInline  float32 = 6
	GapField   float32 = 8
	GapSection float32 = 12
	PadRow     float32 = 8
	PadCard    float32 = 10
	PadForm    float32 = 20

	FormControlWidth float32 = 320
	FormLabelBasis   float32 = 260

	RadiusCard  float32 = 8
	RadiusSmall float32 = 5
)

// WarningInk 是警告色。ui.Theme 只带 Success 和 Danger 两个语义色，警告这一档
// 没有，所以这里按深浅主题各给一个能读的值。
func WarningInk(t *ui.Theme) style.Color {
	if t.Dark {
		return style.Hex("#d9a441")
	}
	return style.Hex("#9b6218")
}

// FaintInk 比 TextMuted 再淡一档，用于说明文字和占位提示。
func FaintInk(t *ui.Theme) style.Color {
	if t.Dark {
		return style.Hex("#6f6f74")
	}
	return style.Hex("#8b929e")
}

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

// SecondaryInk 取次要文字色：显式传入优先，否则回退主题。Theme.TextMuted 是
// 占位淡色，裸 ui.Theme（测试）里没有调色板可查，只能按深浅给固定值。
func SecondaryInk(ink []style.Color) style.Color {
	c := ui.Current()
	if len(ink) > 0 {
		return ink[0]
	}
	return SecondaryInkOf(c.Theme())
}

// SecondaryInkOf 是 SecondaryInk 的无上下文版本，给只有主题的纯函数用。
// secondary 显式传调用方的次要文字色时优先使用。
func SecondaryInkOf(t *ui.Theme, secondary ...style.Color) style.Color {
	if len(secondary) > 0 {
		return secondary[0]
	}
	if t.Dark {
		return style.Hex("#909093")
	}
	return style.Hex("#535b68")
}

// SectionTitle 是小节标题：比正文小一号但加粗。
func SectionTitle(s string) ui.Element {
	return ui.Text(s).Style(style.FontSize(FontSection), style.FontWeight(style.Bold))
}

// ---- 骨架 ----------------------------------------------------------------

// Divider 是卡片之间、工具栏和内容之间的分隔线。
func Divider() {
	ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(style.Palette.Border))
}

// Card 是统一的卡片：面板底色 + 一条跟分隔线同色的细边 + 卡片圆角。底色和
// 描边都走渐变动画，悬停或主题切换都不会硬跳。
func Card(key any, padding, radius float32, build func()) ui.Element {
	e := ui.Column().Key(key).Style(style.Padding(padding), style.Gap(GapField), style.Radius(radius))

	e.Style(style.Background(style.Palette.Surface), style.BorderWidth(1), style.BorderColor(style.Palette.Border), colorTransition())
	return e.Children(build)
}

// FormCard groups related settings without inheriting the compact spacing of
// tool cards. MyGo draws the row dividers; the fields keep their natural height.
func FormCard(key any, title, note string, build func(), ink ...style.Color) ui.Element {
	return Card(key, PadForm, RadiusCard, func() {
		ui.Column().Key("heading").Style(style.Gap(GapTight)).Children(func() {
			ui.Text(title).Style(style.FontSize(FontSubtitle), style.FontWeight(600))
			FieldNote(note, ink...)
		})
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
		ui.Column().Key("control").Style(style.Width(controlWidth), style.MaxWidth(style.Percent(100)), style.MinWidth(0), style.NoShrink(true), style.Align(style.End)).Children(func() {
			control = build()
		})
	})
	return control.LabelledBy(caption).Description(note)
}

// RowCard 是可悬停高亮的列表行卡片。
func RowCard(key any, padding, radius float32, build func()) ui.Element {
	return ui.Column().Key(key).Style(style.Padding(padding), style.Gap(GapInline), style.Radius(radius),
		style.Background(style.Palette.Surface), style.BorderWidth(1), style.BorderColor(style.Palette.Border),
		style.Hover(style.Background(style.Palette.SurfaceHover)), colorTransition()).Children(build)
}

// HoverRow 只给已经自己排好版的行上底色，不动它的内边距和高度。
func HoverRow(e ui.Element, selected bool) ui.Element {
	fill := style.Transparent
	if selected {
		fill = style.Palette.SurfaceHover
	}
	return e.Style(style.Background(fill), style.Hover(style.Background(style.Palette.SurfaceHover)), colorTransition())
}

// SelectableRow 是带悬停和选中态的单行。
func SelectableRow(key any, selected bool, height, padding, radius float32, build func()) ui.Element {
	e := ui.Row().Key(key).Style(style.Height(height), style.Padding(0, padding), style.Gap(GapField), style.Radius(radius), style.Align(style.Center))
	HoverRow(e, selected)
	return e.Children(build)
}

// ---- 页头与小节 ----------------------------------------------------------

// PageHeader 是页面顶部：标题、可选的副标题，右边一组操作，下方一条分隔线。
func PageHeader(title, subtitle string, actions func()) {
	ui.Row().Style(style.Gap(GapSection), style.Align(style.Center)).Children(func() {
		ui.Column().Style(style.Gap(2)).Children(func() {
			ui.Text(title).Style(style.FontSize(FontPageTitle), style.FontWeight(style.Bold))
			if subtitle != "" {
				Muted(subtitle, FontSmall)
			}
		})
		ui.Spacer()

		if actions != nil {
			ui.Row().Style(style.Gap(GapField), style.Align(style.Center)).Children(actions)
		}
	})
	Divider()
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

// EmptyState 是一整块空白区域里的居中提示。
func EmptyState(title, detail string, ink ...style.Color) {
	c := ui.Current()
	ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Align(style.Center), style.Justify(style.Center), style.Gap(GapInline)).Children(func() {

		ui.Text(title).Style(style.FontSize(FontSubtitle), style.TextColor(SecondaryInk(ink)))
		if detail != "" {

			ui.Text(detail).Style(style.FontSize(FontSmall), style.TextColor(FaintInk(c.Theme())))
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
	c := ui.Current()
	if message == "" {
		return
	}
	t := c.Theme()
	fg, fill := SecondaryInk(ink), style.Palette.SurfaceHover
	switch tone {
	case NoticeInfo:
		fg, fill = style.Palette.Accent, t.Accent.Alpha(0.10)
	case NoticeOK:
		fg, fill = style.Palette.Success, t.Success.Alpha(0.10)
	case NoticeWarn:
		warn := WarningInk(t)
		fg, fill = warn, warn.Alpha(0.10)
	case NoticeDanger:
		fg, fill = style.Palette.Danger, t.Danger.Alpha(0.10)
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
func ErrorText(message string) ui.Element {
	c := ui.Current()
	text := ui.Text(strings.Join(strings.Fields(message), " ")).Style(style.FontSize(FontSmall), style.TextColor(style.Palette.
		Danger), style.Width(style.Fill), style.MinWidth(0), style.SingleLine(true)).Selectable()
	Tooltip(text, message)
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

	ErrorText(message)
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
