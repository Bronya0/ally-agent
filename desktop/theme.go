// SPDX-License-Identifier: GPL-3.0-only
package desktop

// This file is the single source of truth for visual tokens: colours, spacing,
// radii, font sizes and the stroke icon set. Page code must not hard-code
// colours or magic sizes; it composes the widgets in ui_widgets.go instead.

import (
	"ally-dev/desktop/uikit"
	backend "ally-dev/internal/app"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// ---- Motion --------------------------------------------------------------

// motionFade is the shared hover and focus colour transition. Borders and fills
// snap by default, which reads as a jolt the instant one lights up; every
// interactive surface fades the same way instead.
const motionFade = uikit.HoverDuration

// fadeColor animates a hover/focus colour on e. It needs a stable element key:
// an element rebuilt without one smooths nothing, because the animation state
// lives on the node, which is why interactive widgets are created with c.Key.
func fadeColor(e ui.Element, key string, target style.Color) style.Color {
	return target
}

// ---- Design tokens -------------------------------------------------------

const (
	settingsMaxWidth             = uikit.PageWidth
	settingsControlWidth         = uikit.FormControlWidth
	settingsNumberWidth  float32 = 200
	// 间距与圆角刻度也只有一份，在 uikit 的 Gap*/Pad*/Radius*；这里只是别名。
	// gapPage、padPage、radiusControl 是 desktop 自己的页面尺度，uikit 没有对应档。
	gapTight              = uikit.GapTight
	toolTreeInset float32 = 6
	gapInline             = uikit.GapInline
	gapField              = uikit.GapField
	gapSection            = uikit.GapSection
	gapPage               = uikit.PageGap
	padRow                = uikit.PadRow
	padCard               = uikit.PadCard
	padPage               = uikit.PagePadding

	radiusCard    = uikit.RadiusCard
	radiusControl = uikit.CompactControlRadius
	radiusSmall   = uikit.RadiusSmall

	heightHeader           = uikit.CaptionHeight
	heightRail             = uikit.CaptionHeight
	heightControl          = uikit.ButtonHeightSmall
	heightRow      float32 = 26
	heightTabRow   float32 = 32
	heightRailItem         = uikit.NavRowHeight
	// widthRailCollapsed holds the selected square on the same left edge as an
	// expanded row, so the tinted block does not step sideways when the rail
	// collapses: 45 - 1 border - 4 padding leaves 40, and (40-32)/2 = 4 puts the
	// square at 2 + 4 = 6, exactly where the expanded row starts.
	widthRailCollapsed float32 = 45
	paneDividerWidth   float32 = 1
	// railPadH is the collapsed rail's horizontal padding.
	railPadH float32 = 2
	// heightRailItemCollapsed is the side of a collapsed entry: a square badge,
	// not a row. It stays smaller than the expanded row on purpose, so the badge
	// keeps the collapsed rail 45 wide and its icon on the same column.
	heightRailItemCollapsed = uikit.NavBadgeSize
	// Both states draw the same 20, centred in a square as tall as a row: the icon
	// keeps its size (a 20 glyph in a 32 square reads as a badge, not a speck) and
	// its height, so collapsing only turns the row into that square.
	sizeRailIcon          = uikit.NavIconSize
	sizeRailIconCollapsed = uikit.NavCollapsedIconSize
	sizeRailToggleIcon    = uikit.NavToggleIconSize
	// 折叠三角按角色分档，同一个角色里不再出现第二个尺寸：
	// sizeCaretGroupCard 是工具组卡标题栏（与 15 级摘要图标同高），sizeCaretRow 是
	// 卡内的命令行，sizeCaretInline 是弹层和侧栏的紧凑行，sizeCaretBlock 是内容区块头
	// （与 disclosure 的 fsSmall 同档，带箭头只用 disclosure）。
	sizeCaretGroupCard float32 = 16
	sizeCaretRow       float32 = 11
	sizeCaretInline    float32 = 10
	sizeCaretBlock     float32 = 13
	// fontRailLabel 是侧栏自己的字号：比正文小一点，又比 13 好读；其余字号一律取
	// uikit 的 Font*。
	fontRailLabel = uikit.NavFontSize
	// logoFontSize fits the collapsed rail's whole 45 wide column, and leaves room
	// beside the 12 DIP inset of an expanded rail at its minimum width.
	logoFontSize    float32 = 16
	radiusRailBadge         = uikit.NavBadgeRadius
	widthModalWide  float32 = 760
	widthModal      float32 = 580
	widthModalSmall float32 = 460

	// 字号刻度只有一份，在 uikit 的 Font*；这里只是 desktop 侧的别名，调用点用
	// fs* 更贴近界面语义。要调字号请改 uikit，不要在调用点写数字。
	fsDisplay     = uikit.FontDisplay
	fsStat        = uikit.FontStat
	fsPageTitle   = uikit.FontPageTitle
	fsHeadline    = uikit.FontHeadline
	fsHeading     = uikit.FontHeading
	fsDialogTitle = uikit.FontDialogTitle
	fsGlyph       = uikit.FontGlyph
	fsSubtitle    = uikit.FontSubtitle
	fsBody        = uikit.FontBody
	fsSection     = uikit.FontSection
	fsSmall       = uikit.FontSmall
	fsTiny        = uikit.FontTiny
	fsCaption     = uikit.FontCaption
	fsMicro       = uikit.FontMicro
	fsAux         = uikit.FontTiny
	// 编辑器和工具卡正文是 desktop 自己的尺度。
	fsEditor float32 = 15
	fsDiff   float32 = 13.5
	// diff 记号列宽：一个等宽字符的宽度。
	diffMarkerWidth float32 = 10
	// diff 行高：记号、行号、代码共用，行高加上下内边距等于 diff 行的最小高度。
	diffLineHeight float32 = 20
	// Chat-parity tokens, mirroring main's CSS variables (--ally-tool-font-size
	// 15px for tool verbs, --ally-aux-font-size 12px for support lines).
	fsTool float32 = 15
)

// secondaryInk is the tone of secondary text: timestamps, counts, captions.
// It stays at the palette's muted while Theme.TextMuted carries the fainter
// placeholder tone, so pass it down to leaf helpers that only see the context.
func (a *desktop) secondaryInk() style.Color { return a.currentPalette().muted }

// Tool names use the existing appearance-aware accent; parameters, purposes
// and timing remain secondary. Destructive and failed states use semantic ink.
func (a *desktop) toolTitleInk() style.Color { return a.currentPalette().accent }

func colDanger() style.Color { return errCol }

// ---- Selection -----------------------------------------------------------
// One selected look for the whole desktop, so a page never assembles its own
// "this one is chosen" styling. selectionFill and selectionEdge come from the
// shared kit tokens; selectionInk is the accent every selected label uses.

func selectionFill(tone style.Color) style.Color { return uikit.SelectedFill(tone) }

// palette keeps app-specific chrome and persisted palette metadata. Shared
// surfaces and accents are supplied by uikit's built-in themes.
//
// The index into palettes is what native-ui.json stores as "palette", so an
// entry may be retired but never deleted or reordered — an old value still has
// to decode into something sane.
type palette struct {
	name                                                    string
	dark                                                    bool
	bg, panel, line, accent, accentText, text, muted, hover style.Color
	// hint is what empty inputs show: muted faded toward the background, so an
	// empty composer stops shouting. It rides Theme.TextMuted, the tone MyGo
	// paints placeholders in; muted itself stays put for secondary text.
	hint style.Color
	// chrome is the header's neutral base before its accent tint. The rail,
	// explorer and active workspace tab share the main content background.
	chrome style.Color
	// header, when set, replaces the derived header tint in light mode.
	header style.Color
	// Complete presets can supply literal website colors instead of derived tints.
	wordmark, accentHover, accentPressed, selection style.Color
}

// chromeColor keeps both sidebars continuous with the main content surface.
func (p palette) chromeColor() style.Color {
	return p.bg
}

func (p palette) headerColor() style.Color {
	if p.dark {
		// One fixed neutral charcoal for every dark palette. Keep it distinct
		// from the background-filled active workspace tab, and keep window
		// controls on the same surface.
		return style.Hex("#28282a")
	}
	if p.header.A != 0 {
		return p.header
	}
	base := p.chrome
	if base.A == 0 {
		base = p.panel
	}
	return base.Mix(p.accent, 0.08)
}

// Resting edges — cards, chips, inputs, buttons, popups — are the palette line
// as-is. They used to fold 14–16% of the text colour in, which drew a stroke
// brighter than the panel behind it, so every surface read as a bright outline.
// Only hover and emphasis may lift an edge, and only by this much.
const edgeHoverMix float32 = 0.18

// Palette indices are the value native-ui.json stores as "palette", so they
// are part of the on-disk format: reusing a number, reordering the table or
// deleting an entry silently repaints every existing profile. Append new looks
// at the end instead, and retire one by remapping it in currentPalette.
//
// palettes, lightAccents and markdownPalettes are all addressed by this value
// and must keep the same length and order.
const (
	paletteBlue   = 0 // 蓝色 — dark surface base and the default accent
	paletteLight  = 1 // 亮色 — light surface base; retired as an accent choice
	paletteAmber  = 2 // 琥珀
	paletteOcean  = 3 // 海洋 — retired, remapped to paletteBlue
	paletteForest = 4 // 森林
	paletteViolet = 5 // 紫罗兰
	paletteMeadow = 6 // 青禾 — the website's paper, ink and sage in light mode
	paletteNative = 7 // 原生
	paletteTeal   = 8
	paletteRose   = 9
	paletteIndigo = 10
	paletteKhaki  = 11
	paletteCodex  = 12

	// defaultPalette is the accent a profile without a saved choice starts on.
	defaultPalette = paletteBlue
)

// paletteChoices is presentation order only; persisted palette IDs stay stable.
var paletteChoices = [...]int{paletteNative, paletteBlue, paletteAmber, paletteForest, paletteViolet, paletteTeal, paletteRose, paletteIndigo, paletteKhaki, paletteCodex}

// Stored palette numbers remain stable; uikit IDs identify their shared colors.
var paletteThemeIDs = [...]uikit.ThemeID{
	paletteBlue: uikit.ThemeBlue, paletteLight: uikit.ThemeBlue,
	paletteAmber: uikit.ThemeAmber, paletteForest: uikit.ThemeForest,
	paletteViolet: uikit.ThemeViolet, paletteNative: uikit.ThemeNative,
	paletteTeal: uikit.ThemeTeal, paletteRose: uikit.ThemeRose,
	paletteIndigo: uikit.ThemeIndigo, paletteKhaki: uikit.ThemeKhaki, paletteCodex: uikit.ThemeCodex,
}

func builtinAccent(id uikit.ThemeID, dark bool) style.Color {
	return uikit.BuiltinThemeColors(id, dark).Accent
}

var khakiChrome = style.Hex("#faf8f4")

// paletteBlue and paletteLight select the dark/light app-specific bases.
var palettes = []palette{
	// paletteBlue: dark base surface, and the default accent.
	{name: "蓝色", dark: true, accent: builtinAccent(uikit.ThemeBlue, true)},
	// paletteLight: light base surface; its accent is never used, lightAccents
	// supplies it.
	{name: "亮色", dark: false, accent: style.Hex("#4d6bd8"), chrome: style.Hex("#f9fafb")},
	// paletteAmber
	{name: "琥珀", dark: true, accent: builtinAccent(uikit.ThemeAmber, true)},
	// paletteOcean: retired, kept so old preference files still decode.
	{name: "海洋", dark: true, bg: style.Hex("#151a1f"), panel: style.Hex("#1a2027"), line: style.Hex("#28323c"), accent: style.Hex("#63b3d8"), accentText: style.Hex("#0d1418"), text: style.Hex("#c6d0d8"), muted: style.Hex("#8896a2"), hover: style.Hex("#222b34"), hint: style.Hex("#5c686f")},
	// paletteForest
	{name: "森林", dark: true, accent: builtinAccent(uikit.ThemeForest, true)},
	// paletteViolet
	{name: "紫罗兰", dark: true, accent: builtinAccent(uikit.ThemeViolet, true)},
	// Retired ID remains reserved for existing preference files.
	{name: "青禾", dark: true, accent: style.Hex("#9dbb9f")},
	{name: "原生", dark: true, accent: builtinAccent(uikit.ThemeNative, true), header: style.Hex("#e5ebf2")},
	{name: "青瓷", dark: true, accent: builtinAccent(uikit.ThemeTeal, true)},
	{name: "玫瑰", dark: true, accent: builtinAccent(uikit.ThemeRose, true)},
	{name: "靛蓝", dark: true, accent: builtinAccent(uikit.ThemeIndigo, true)},
	{name: "暖灰卡其", dark: true, accent: builtinAccent(uikit.ThemeKhaki, true)},
	{name: "柔彩", dark: true, accent: builtinAccent(uikit.ThemeCodex, true)},
}

// lightAccents is the light-mode accent for the same indices. The dark pastels
// read as washed-out grey-blue on a white surface, so each one has a saturated
// counterpart. paletteLight owns the one in its row.
var lightAccents = []style.Color{
	builtinAccent(uikit.ThemeBlue, false), // blue
	builtinAccent(uikit.ThemeBlue, false), // legacy light
	builtinAccent(uikit.ThemeAmber, false),
	style.Hex("#126f91"), // ocean
	builtinAccent(uikit.ThemeForest, false),
	builtinAccent(uikit.ThemeViolet, false),
	style.Hex("#25624a"), // meadow
	builtinAccent(uikit.ThemeNative, false),
	builtinAccent(uikit.ThemeTeal, false),
	builtinAccent(uikit.ThemeRose, false),
	builtinAccent(uikit.ThemeIndigo, false),
	builtinAccent(uikit.ThemeKhaki, false),
	builtinAccent(uikit.ThemeCodex, false),
}

func (a *desktop) currentPalette() palette {
	idx := a.prefs.Palette
	if idx < 0 || idx >= len(palettes) {
		idx = defaultPalette
	}
	if idx == paletteOcean || idx == paletteMeadow {
		// Retired: an old choice lands on the blue accent instead of a colour
		// the settings page can no longer show as selected.
		idx = paletteBlue
	}
	base := paletteBlue
	if a.prefs.Appearance == "light" || (a.prefs.Appearance == "" && idx == paletteLight) ||
		(a.prefs.Appearance == "auto" && a.autoAppearance.Mode == "light") {
		base = paletteLight
	}
	p := palettes[base]
	p.name = palettes[idx].name
	p.accent = palettes[idx].accent
	if palettes[idx].header.A != 0 {
		p.header = palettes[idx].header
	}
	if !p.dark {
		// Light accents have their own saturated palette. Mixing a pastel dark
		// accent with neutral text made every theme look grey-blue.
		p.accent = lightAccents[idx]
	}
	if id := paletteThemeIDs[idx]; id != "" {
		colors := uikit.BuiltinThemeColors(id, p.dark)
		p.bg, p.panel, p.hover, p.line = colors.Background, colors.Surface, colors.Hover, colors.Border
		p.text, p.muted, p.hint = colors.Text, colors.Secondary, colors.Placeholder
		p.accent, p.accentText = colors.Accent, colors.AccentText
		if idx == paletteKhaki && !p.dark {
			p.chrome = khakiChrome
		}
	}
	return p
}

// wordmarkGradientColor approximates the original silver → accent → cool
// silver → silver gradient at a point across the four-letter wordmark.
func wordmarkGradientColor(p palette, at float32) style.Color {
	if p.wordmark.A != 0 {
		return p.wordmark
	}
	silver := style.Hex("#f8fafc")
	coolSilver := style.Hex("#d7dde8")
	if !p.dark {
		// Keep the wordmark legible on the white header while retaining its
		// silver-to-accent gradient.
		silver = style.Hex("#4d5868")
		coolSilver = style.Hex("#697487")
	}
	switch {
	case at <= 0.4:
		return silver.Mix(p.accent, at/0.4)
	case at <= 0.75:
		return p.accent.Mix(coolSilver, (at-0.4)/0.35)
	default:
		return coolSilver.Mix(silver, (at-0.75)/0.25)
	}
}

// syncNativeAppearance keeps the OS frame in the same appearance as the
// custom UI. Setting the ui.Context theme alone does not theme the HWND;
// Windows 10 otherwise leaves a white sizing border around a dark window.
// Call on appearance changes, never during view construction.
func (a *desktop) syncNativeAppearance() {
	p := a.currentPalette()
	source := mygo.ThemeLight
	if p.dark {
		source = mygo.ThemeDark
	}
	mygo.Theme.SetSource(source)
	if a.win != nil {
		_ = a.win.SetBackgroundColor(fmt.Sprintf("#%02x%02x%02x", p.bg.R, p.bg.G, p.bg.B))
		configureWindowFrame(a.win, p.headerColor())
	}
}

func (a *desktop) theme() *ui.Theme {
	p := a.currentPalette()
	t := ui.DarkTheme()
	if !p.dark {
		t = ui.LightTheme()
	}
	t.Background = p.bg
	t.Surface = p.panel
	t.SurfaceHover = p.hover
	t.SurfacePressed = p.hover
	t.Border = p.line
	// Give each tooltip its own dwell time instead of flashing a chain of
	// prompts as the pointer moves across the toolbar.
	t.TooltipDelay = 900 * time.Millisecond
	t.TooltipWarm = -1
	t.ScrollbarWidth = 4
	t.Scrollbar = p.text.Alpha(0.24)
	t.Accent = p.accent
	// Keep Ally's accent instead of MyGo's default gray in inactive windows.
	t.InactiveAccent = style.Color{}
	t.AccentHover = p.accent.Mix(style.Hex("#ffffff"), 0.18)
	t.AccentPressed = p.accent.Mix(style.Hex("#000000"), 0.12)
	if !p.dark {
		t.AccentHover = p.accent.Mix(p.text, 0.18)
		t.AccentPressed = p.accent.Mix(p.text, 0.26)
	}
	if p.accentHover.A != 0 {
		t.AccentHover = p.accentHover
	}
	if p.accentPressed.A != 0 {
		t.AccentPressed = p.accentPressed
	}
	t.AccentText = p.accentText
	t.Text = p.text
	uikit.ApplyMenuHighlight(t)
	// TextMuted carries the placeholder tone: MyGo paints empty inputs in it.
	// Secondary text keeps muted through secondaryInk, passed down from the
	// palette by the caller.
	t.TextMuted = p.hint
	t.Danger = errCol
	t.Success = okColor
	t.Warning = warnCol
	if !t.Dark {
		t.Success = uikit.ToneColorForTheme(t, uikit.Success)
		t.Warning = uikit.ToneColorForTheme(t, uikit.Warning)
		t.Danger = uikit.ToneColorForTheme(t, uikit.Error)
	}
	t.Focus = p.accent
	t.Selection = p.accent.Alpha(0.30)
	if p.selection.A != 0 {
		t.Selection = p.selection
	}
	t.Font = nativeFontFamily()
	t.FontSize = 13
	t.Radius = radiusControl
	return t
}

// Raw base colours used by the token presets above.
var (
	userBubbleDark = style.Hex("#29292c")
	bg             = style.Hex("#1b1b1b")
	panel          = style.Hex("#212122")
	panelAlt       = style.Hex("#1f1f20")
	line           = style.Hex("#333335")
	green          = style.Hex("#8da5df")
	hoverBg        = style.Hex("#2b2b2e")
	softText       = style.Hex("#9a9a9f")
	faint          = style.Hex("#6f6f74")
	okColor        = style.Hex("#4ec87e")
	warnCol        = style.Hex("#d9a441")
	errCol         = style.Hex("#f07878")
)

// ---- Icons ---------------------------------------------------------------

// sshGlyph 是 SSH 的标志：一块终端屏，右下连着一个远端节点。侧边栏、菜单和
// 托盘里的 SSH 条目共用这一份路径。
var sshGlyph = `<g stroke-width="1.9"><rect x="2.5" y="2.5" width="19" height="11.5" rx="2.5"/><path d="m7 6 2.5 2.5L7 11m6 0h4M12 14v4a2 2 0 0 0 2 2h3"/><circle cx="19.5" cy="20" r="2.5"/></g>`

var iconPaths = map[string]string{
	"chat":        `<path d="M4 5h16v11H9l-5 4z"/><path d="M8 9h8M8 12.5h5"/>`,
	"skills":      `<path d="m9 15-2 2a4 4 0 0 1-5-5l4-4a4 4 0 0 1 5 0m2 1 2-2a4 4 0 0 1 5 5l-4 4a4 4 0 0 1-5 0M8 16l8-8"/>`,
	"mcp":         `<rect x="4" y="3" width="16" height="16" rx="2"/><path d="M4 15h16M8 7v3m8-3v3M8 22h8"/>`,
	"models":      `<rect x="8" y="2" width="8" height="5" rx="1"/><path d="M12 7v5M4 12h16M4 12v4m8-4v4m8-4v4"/><rect x="1" y="16" width="6" height="5" rx="1"/><rect x="9" y="16" width="6" height="5" rx="1"/><rect x="17" y="16" width="6" height="5" rx="1"/>`,
	"ssh":         sshGlyph,
	"stats":       `<path d="M3 3v18h19M7 16v-5m5 5V6m5 10V9"/>`,
	"tasks":       `<rect x="3" y="3" width="18" height="18" rx="2"/><path d="M8 3v18M12 7h5m-5 4h5m-5 4h3"/>`,
	"plugins":     `<path d="M10 3h4v3a2 2 0 1 0 4 0h3v4h-3a2 2 0 1 0 0 4h3v4h-4a2 2 0 1 0-4 0H6v-4a2 2 0 1 0 0-4H3V6h4a2 2 0 1 0 3-3z"/>`,
	"settings":    `<path d="m9 3 1-1h4l1 1 1 3 3 1 1 4-1 2-1 3v3l-3 2-3-1h-3l-3 1-3-2v-3l-1-3-1-2 1-4 3-1z"/><circle cx="12" cy="11" r="4"/>`,
	"network":     `<circle cx="12" cy="12" r="9"/><path d="M3 12h18M12 3c-3 3-4 6-4 9s1 6 4 9M12 3c3 3 4 6 4 9s-1 6-4 9"/>`,
	"folder":      `<path d="M3 6h7l2 2h9v11H3z"/>`,
	"folderopen":  `<path d="M3 6h7l2 2h9l-2 11H3zM3 6V4h7l2 2h7v2"/>`,
	"addfolder":   `<path d="M3 6h7l2 2h9v5M3 6V4h7l2 2h7v2M3 6v13h8m7-5v8m-4-4h8"/>`,
	"history":     `<path d="M3 5v5h5M3 10a9 9 0 1 1 1 8M12 6v6l4 2"/>`,
	"plus":        `<path fill="currentColor" stroke="none" d="M11.2 4h1.6v7.2H20v1.6h-7.2V20h-1.6v-7.2H4v-1.6h7.2z"/>`,
	"home":        `<path d="m4 9 8-6 8 6v10a2 2 0 0 1-2 2H6a2 2 0 0 1-2-2zM9 15h6"/>`,
	"menu":        `<path d="M4 6h16M4 12h16M4 18h16"/>`,
	"expand":      `<path d="m5 5 7 7-7 7m7-14 7 7-7 7"/>`,
	"collapse":    `<path d="m19 5-7 7 7 7M12 5 5 12l7 7"/>`,
	"close":       `<path d="m6 6 12 12M6 18 18 6"/>`,
	"power":       `<path d="M6 5.3a9 9 0 1 0 12 0M12 3v9"/>`,
	"min":         `<path d="M5 12h14"/>`,
	"max":         `<rect x="5" y="5" width="14" height="14" rx="1"/>`,
	"restore":     `<rect x="4" y="7" width="12" height="12" rx="1"/><path d="M8 7V4h12v12h-4"/>`,
	"send":        `<path d="m4 13 8-8 8 8M12 5v16"/>`,
	"attachment":  `<path d="M8 12l6-6a4 4 0 0 1 6 6l-8 8a6 6 0 0 1-8-8l8-8M7 15l8-8"/>`,
	"toolbox":     `<rect x="3" y="7" width="18" height="14" rx="2"/><path d="M8 7V5a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2M3 13h18M9 13v2m6-2v2"/>`,
	"terminal":    `<rect x="3" y="4" width="18" height="16" rx="2"/><path d="m7 9 3 3-3 3m6 0h4"/>`,
	"purify":      `<path stroke-width="2" d="M8.5 5.5c-1.5 3-6 6.6-6 10a6 6 0 0 0 12 0c0-3.4-4.5-7-6-10z"/><path fill="currentColor" stroke="none" d="M18 1.5Q18.7 5.3 22.5 6Q18.7 6.7 18 10.5Q17.3 6.7 13.5 6Q17.3 5.3 18 1.5z"/>`,
	"trash":       `<path d="M4 7h16M9 7V4h6v3m-8 0 1 14h8l1-14M10 11v6m4-6v6"/>`,
	"edit":        `<path d="M12 20h9M16.5 3.5a2.1 2.1 0 0 1 3 3L7 19l-4 1 1-4z"/>`,
	"refresh":     `<path d="M21 12a9 9 0 1 1-3-6.7M21 4v5h-5"/>`,
	"download":    `<path d="M12 3v12m-5-5 5 5 5-5M4 20h16"/>`,
	"upload":      `<path d="M12 21V9m-5 5 5-5 5 5M4 4h16"/>`,
	"copy":        `<rect x="9" y="9" width="12" height="12" rx="2"/><path d="M5 15V4a1 1 0 0 1 1-1h10"/>`,
	"check":       `<path d="m4 12 5 5L20 6"/>`,
	"alert":       `<path d="M12 3 2 21h20zM12 9v5m0 3v.5"/>`,
	"info":        `<circle cx="12" cy="12" r="9"/><path d="M12 11v6M12 7.5v.5"/>`,
	"play":        `<path d="m6 4 14 8-14 8z"/>`,
	"microphone":  `<rect x="9" y="2" width="6" height="12" rx="3"/><path d="M5 10a7 7 0 0 0 14 0M12 17v5m-4 0h8"/>`,
	"stop":        `<rect x="6" y="6" width="12" height="12" rx="1"/>`,
	"fileplus":    `<path d="M6 3h8l4 4v14H6zM14 3v5h4M8.5 14h7M12 10.5v7"/>`,
	"calculator":  `<rect x="5" y="3" width="14" height="18" rx="2"/><path d="M8 7h8M9 12h.5m5 0h.5M9 17h.5m5 0h.5"/>`,
	"camera":      `<rect x="3" y="6" width="18" height="14" rx="2"/><path d="M8 6l2-3h4l2 3"/><circle cx="12" cy="13" r="3.5"/>`,
	"transfer":    `<path d="M8 21V3l-4 4M16 3v18l4-4"/>`,
	"file":        `<path d="M6 2h8l4 4v16H6zM14 2v5h5"/>`,
	"code":        `<path d="m8 7-5 5 5 5M16 7l5 5-5 5"/>`,
	"image":       `<rect x="3" y="3" width="18" height="18" rx="2"/><circle cx="9" cy="9" r="2"/><path d="m21 16-5-5-6 6"/>`,
	"fork":        `<circle cx="5" cy="12" r="2.5"/><circle cx="18" cy="5" r="2.5"/><circle cx="18" cy="19" r="2.5"/><path d="m7.2 11 8.6-4.8M7.2 13l8.6 4.8"/>`,
	"link":        `<path d="M10 13a5 5 0 0 0 7 0l3-3a5 5 0 0 0-7-7l-1 1M14 11a5 5 0 0 0-7 0l-3 3a5 5 0 0 0 7 7l1-1"/>`,
	"external":    `<path d="M14 3h7v7M21 3l-9 9M18 14v6H4V6h6"/>`,
	"search":      `<circle cx="10.5" cy="10.5" r="6.5"/><path d="m16 16 5 5"/>`,
	"filter":      `<path d="M3 5h18l-7 8v6l-4 2v-8z"/>`,
	"chevron":     `<path d="m9 6 6 6-6 6"/>`,
	"chevrondown": `<path d="m6 9 6 6 6-6"/>`,
	"chevronup":   `<path d="m6 15 6-6 6 6"/>`,
	"arrowup":     `<path d="M12 19V5m-7 7 7-7 7 7"/>`,
	"arrowdown":   `<path d="M12 5v14m7-7-7 7-7-7"/>`,
	"dot":         `<circle cx="12" cy="12" r="4"/>`,
	"book":        `<path d="M3.5 5.5c3.1 -1.1 6.2 -0.7 8.5 1.5v13c-2.5 -2.1 -5.6 -2.5 -8.5 -1.5zM20.5 5.5c-3.1 -1.1 -6.2 -0.7 -8.5 1.5v13c2.5 -2.1 5.6 -2.5 8.5 -1.5z"/>`,
	"shield":      `<path d="M12 3 4 6v6c0 5 4 8 8 9 4-1 8-4 8-9V6z"/><path d="m9 12 2 2 4-4"/>`,
	"globe":       `<circle cx="12" cy="12" r="9"/><path d="M3 12h18M12 3c3 3 3 15 0 18-3-3-3-15 0-18z"/>`,
	"server":      `<rect x="3" y="3" width="18" height="7" rx="2"/><rect x="3" y="14" width="18" height="7" rx="2"/><path d="M7 6.5h.5M7 17.5h.5"/>`,
	"database":    `<ellipse cx="12" cy="6" rx="8" ry="3"/><path d="M4 6v12c0 2 4 3 8 3s8-1 8-3V6M4 12c0 2 4 3 8 3s8-1 8-3"/>`,
	"clock":       `<circle cx="12" cy="12" r="9"/><path d="M12 7v5l3 2"/>`,
	"star":        `<path d="m12 3 2.8 6 6.2.9-4.5 4.4 1 6.2-5.5-3-5.5 3 1-6.2L3 9.9 9.2 9z"/>`,
	"key":         `<circle cx="8" cy="15" r="4"/><path d="m11 12 9-9m-3 3 3 3m-6 0 2 2"/>`,
	"package":     `<path d="m12 2 9 5v10l-9 5-9-5V7zM3 7l9 5 9-5M12 12v10"/>`,
	"brain":       `<path d="M9 3a4 4 0 0 0-4 4 4 4 0 0 0-1 7 4 4 0 0 0 5 6V3zM15 3a4 4 0 0 1 4 4 4 4 0 0 1 1 7 4 4 0 0 1-5 6V3z"/>`,
	"wand":        `<path d="m4 20 10-10M13 5l1.5 3.5L18 10l-3.5 1.5L13 15l-1.5-3.5L8 10l3.5-1.5z"/>`,
	"pause":       `<rect x="7" y="5" width="3" height="14"/><rect x="14" y="5" width="3" height="14"/>`,
	"lock":        `<rect x="4" y="10" width="16" height="11" rx="2"/><path d="M8 10V7a4 4 0 0 1 8 0v3"/>`,
	"grid":        `<rect x="3" y="3" width="7" height="7"/><rect x="14" y="3" width="7" height="7"/><rect x="3" y="14" width="7" height="7"/><rect x="14" y="14" width="7" height="7"/>`,
	"list":        `<path d="M8 6h13M8 12h13M8 18h13M3 6h.5M3 12h.5M3 18h.5"/>`,
	"sword":       `<path d="M14 3h7v7L9 22l-4-4zM6 18l-3 3M15 8l1 1"/>`,
	"robot":       `<rect x="4" y="7" width="16" height="12" rx="3"/><path d="M12 3v4M9 13h.5M14.5 13h.5M9 17h6"/>`,
}

var icons = func() map[string]*ui.SVG {
	m := map[string]*ui.SVG{}
	for k, p := range iconPaths {
		m[k] = ui.MustParseSVG([]byte(`<svg width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round">` + p + `</svg>`))
	}
	// Expose the existing speech-bubble glyph separately from the Agent rail icon.
	m["chat-bubble"] = m["chat"]
	return m
}()

// ---- Formatting ----------------------------------------------------------

func fmtK(n int) string {
	switch {
	case n >= 1_000_000_000:
		return fmt.Sprintf("%.1fB", float64(n)/1_000_000_000)
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	case n >= 1_000:
		return fmt.Sprintf("%.1fk", float64(n)/1_000)
	}
	return strconv.Itoa(n)
}

// tokenUnits renders a token estimate in thousands: 28 → "0.0k", 816 → "0.8k",
// 26_045 → "26k". The estimate is rough, so one decimal below 1k is as fine as
// the panel needs, and everything above it stays whole.
func tokenUnits(n int) string {
	switch {
	case n >= 999_500_000: // rounds up to one gigatoken
		return "1G"
	case n >= 999_500: // rounds up to one megatoken
		return strconv.Itoa((n+500_000)/1_000_000) + "M"
	case n >= 1_000:
		return strconv.Itoa((n+500)/1_000) + "k"
	case n <= 0:
		return "0k"
	}
	text := fmt.Sprintf("%.1f", float64(n)/1_000)
	if text == "1.0" { // 999 rounds up to a whole thousand
		return "1k"
	}
	return text + "k"
}

func trimZero(v float64) string {
	if v >= 100 {
		return fmt.Sprintf("%.0f", v)
	}
	return strings.TrimSuffix(fmt.Sprintf("%.1f", v), ".0")
}

func fmtBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for value := n / unit; value >= unit && exp < 4; value /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGTP"[exp])
}

func fmtTime(ms int64) string {
	if ms <= 0 {
		return "-"
	}
	return time.UnixMilli(ms).Local().Format("01-02 15:04")
}

// fmtDur renders card timings with the backend's shared whole-second format,
// so a tool card, a sub-agent summary and a scheduled-task summary never
// disagree about how long the same run took.
func fmtDur(ms int64) string {
	return backend.FormatDurationMS(ms)
}

// pctOf renders a whole-number percentage: the footer is a glanceable badge,
// so 12.4% only ever reads as 12%. math.Round keeps halves round-half-up instead
// of the format verb's round-half-to-even.
func pctOf(v, total int) string {
	if total <= 0 {
		return "0%"
	}
	return fmt.Sprintf("%d%%", int(math.Round(float64(v)*100/float64(total))))
}

// short cuts s to n runes for a one-line label. Cutting is cutRunes', so the
// common case of a title that already fits copies nothing.
func short(s string, n int) string {
	// Only truncated labels are flattened. A CR does not consume budget.
	for i, r := range s {
		if r == '\r' {
			continue
		}
		if n <= 0 {
			return strings.ReplaceAll(strings.ReplaceAll(s[:i], "\r", ""), "\n", " ") + "…"
		}
		n--
	}
	return s
}

// cutRunes cuts s after n runes and reports whether it cut. It walks the rune
// boundaries rather than copying the text into a rune slice: callers run it for
// every visible message on every frame.
func cutRunes(s string, n int) (string, bool) {
	if n <= 0 {
		return "", s != ""
	}
	count := 0
	for i := range s {
		if count == n {
			return s[:i], true
		}
		count++
	}
	return s, false
}

func boolValue(p *bool) bool { return p != nil && *p }

func boolPtr(v bool) *bool { return &v }

// ---- Untyped event/message map helpers ----------------------------------

func str(p map[string]any, k string) string {
	s, _ := p[k].(string)
	return s
}

func num(p map[string]any, k string) float64 {
	switch v := p[k].(type) {
	case float64:
		return v
	case float32:
		return float64(v)
	case int:
		return float64(v)
	case int64:
		return float64(v)
	}
	return 0
}

func obj(p map[string]any, k string) map[string]any {
	m, _ := p[k].(map[string]any)
	return m
}

func list(p map[string]any, k string) []any {
	switch values := p[k].(type) {
	case []any:
		return values
	case []map[string]any:
		out := make([]any, len(values))
		for i, value := range values {
			out[i] = value
		}
		return out
	}
	return nil
}

func boolOf(p map[string]any, k string) bool {
	v, _ := p[k].(bool)
	return v
}

func nativeFontFamily() string { return appFontFamily }

const (
	// interFamily is the name the bundled Inter files register under.
	interFamily = "Inter"
	// Inter covers Latin letters and digits; system-ui handles CJK and other
	// missing glyphs. An explicit list also avoids repeated font matching.
	appFontFamily = interFamily + ", system-ui"
	// Aligned output needs fixed advances. Always name the fallbacks rather
	// than using a bare "monospace", which re-matches each run.
	monoFontFamily = "Consolas, Menlo, DejaVu Sans Mono, Liberation Mono, Courier New, " + appFontFamily
)
