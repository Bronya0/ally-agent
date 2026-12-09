// SPDX-License-Identifier: GPL-3.0-only
package desktop

// This file is the reusable component layer. Every page composes these
// widgets; colours, sizes and spacing stay in ui_theme.go so the whole native
// UI can be re-skinned or ported by touching two files.

import (
	"ally-dev/desktop/uikit"
	"ally-dev/locales"
	"strconv"
	"strings"
	"time"

	backend "ally-dev/internal/app"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// ---- Text ----------------------------------------------------------------

func muted(s string, size float32, ink ...style.Color) ui.Element {
	return uikit.Muted(s, size, ink...)
}

var monoFamily = nativeFontFamily()

// ---- Identities ----------------------------------------------------------

// widgetKey builds a widget key without fmt: a frame builds one for every row it
// shows, and parsing a format costs more than the string it returns. An empty id
// drops that part, so widgetKey("export", "", 7) is "export-7".
func widgetKey(prefix, id string, n int) string {
	var num [20]byte
	digits := strconv.AppendInt(num[:0], int64(n), 10)
	var b strings.Builder
	// Sized exactly, so the builder allocates the string once.
	b.Grow(len(prefix) + len(id) + len(digits) + 2)
	b.WriteString(prefix)
	if id != "" {
		b.WriteByte('-')
		b.WriteString(id)
	}
	b.WriteByte('-')
	b.Write(digits)
	return b.String()
}

// rowKey names one cached row identity: the prefix, the row, and whether the
// conversation id is part of it.
type rowKey struct {
	prefix string
	index  int
	withID bool
}

// rowKeyCacheLimit bounds what a conversation keeps of row identities: a long
// transcript visited page by page would otherwise hold one set of strings for
// every message ever shown. Past it the cache starts over.
const rowKeyCacheLimit = 2048

func (t *conversation) keepRowKey(key rowKey, value string) {
	if t.rowKeys == nil || len(t.rowKeys) >= rowKeyCacheLimit {
		t.rowKeys = make(map[rowKey]string, 16)
	}
	t.rowKeys[key] = value
}

// transcriptKey is widgetKey(prefix, t.ID, i), built once per row instead of
// once per frame. UI thread only.
func (t *conversation) transcriptKey(prefix string, i int) string {
	key := rowKey{prefix: prefix, index: i, withID: true}
	if cached, ok := t.rowKeys[key]; ok {
		return cached
	}
	built := widgetKey(prefix, t.ID, i)
	t.keepRowKey(key, built)
	return built
}

// roundKey is widgetKey(prefix, "", i): the keys a round's controls carry,
// which do not name the conversation. UI thread only.
func (t *conversation) roundKey(prefix string, i int) string {
	key := rowKey{prefix: prefix, index: i}
	if cached, ok := t.rowKeys[key]; ok {
		return cached
	}
	built := widgetKey(prefix, "", i)
	t.keepRowKey(key, built)
	return built
}

func sectionTitle(s string) ui.Element {
	return uikit.SectionTitle(s)
}

// ---- Buttons -------------------------------------------------------------
// Everything below is a thin alias over buttons.go, so a call site reads as
// what the button means and the look stays in one place.

func flat(s string) ui.Element {
	return button(nil, s, btnSecondary, false, "")
}

// disclosureKind picks the weight of a disclosure button.
type disclosureKind int

const (
	// disclosureFlat is the page-level button, the same weight as 编辑/取消.
	disclosureFlat disclosureKind = iota
	// disclosureCard is the quiet card action that stays out of the way until
	// the pointer or keyboard reaches it.
	disclosureCard
)

// disclosure is the only way to render a button with a trailing chevron, and
// the button is the only place its label is drawn. Callers never get the
// children hook, because drawing the label there as well showed it twice:
// 市场 市场 ⌄ in the link menus and 详情 详情 ⌄ on a service card.
//
// icon is "chevron" while the section is closed and "chevrondown" while it is
// open; the arrow is chosen per state instead of being rotated, so both states
// keep the same optical weight.
func disclosure(key any, label string, kind disclosureKind, icon string) ui.Element {
	b := ui.ButtonBase()
	if key != nil {
		b.Key(key)
	}
	return disclosureOn(b, label, kind, icon)
}

func disclosureOn(b ui.Element, label string, kind disclosureKind, icon string) ui.Element {
	return disclosureButton(b, label, kind, func() { iconGlyph(icon, fsSmall).Style(style.NoShrink(true)) })
}

func liveDisclosure(key, label string, kind disclosureKind, open *ui.Signal[bool]) ui.Element {
	return disclosureButton(ui.ButtonBase().Key(key), label, kind, func() {
		ui.DynamicOn(open.Get, func(shown bool) {
			icon := "chevron"
			if shown {
				icon = "chevrondown"
			}
			iconGlyph(icon, fsSmall).Style(style.NoShrink(true))
		})
	})
}

func disclosureButton(b ui.Element, label string, kind disclosureKind, icon func()) ui.Element {
	if kind == disclosureCard {
		b = uikit.ActionOn(b, label, uikit.ActionOptions{Style: uikit.Quaternary, Small: true})
	} else {
		b, _ = uikit.ButtonOn(b, label, uikit.ButtonSecondary, false, nil, uikit.ActionOptions{})
	}
	return b.Children(icon)
}

func primary(s string) ui.Element {
	return button(nil, s, btnPrimary, false, "")
}

func dangerButton(s string) ui.Element {
	return button(nil, s, btnDanger, false, "")
}

func dangerIconAction(id, tip, name string, size float32, fn func()) ui.Element {
	return iconButtonSized(id, tip, name, size, iconDanger, fn)
}

// ---- Selection -----------------------------------------------------------
// Every "this one is chosen" control is built from these three: a chip, a
// colour swatch and a vertical row. They paint their own fill, edge and label —
// which is the whole point. flat() / primary() already painted their label, so a
// caller that sets TextColor or Background afterwards changed nothing, and a
// chosen item looked exactly like an unchosen one.

// choiceButton is one chip in a set of mutually exclusive choices (avatar
// styles, risk levels).
func choiceButton(key, text string, selected bool, tone style.Color) ui.Element {
	return choiceChip(key, text, selected, tone, false)
}

// choiceSwatch previews each palette with a small colour dot.
func choiceSwatch(key, text string, selected bool, tone style.Color) ui.Element {
	return choiceChip(key, text, selected, tone, true)
}

func choiceChip(key, text string, selected bool, tone style.Color, toneInk bool) ui.Element {

	b := ui.ButtonBase().Key(key).Label(text).Style(style.Height(heightControl), style.Padding(0, 8), style.Gap(gapTight), style.Radius(radiusControl), style.Hover(style.Background(style.Palette.SurfaceHover)))
	if selected {
		b.Style(style.Background(selectionFill(tone)), style.TextColor(tone))
	}
	return b.Children(func() {
		if toneInk {
			ui.Box().Style(style.Width(8), style.Height(8), style.Radius(4), style.Background(tone))
		}
		ui.Text(text).Style(style.FontSize(fsSmall), style.SingleLine(true))
	})
}

// selectionRow is the vertical-list form of the selected look: accent tint,
// accent ink, bold label and a reserved accent rail, so the text never shifts
// when the choice changes. Used by the settings rail and any other one-of-N list.
func selectionRow(key any, text string, selected bool, ink ...style.Color) ui.Element {
	text = locales.Text(text)

	b := ui.ButtonBase().Key(key).Style(style.Width(style.Fill), style.Height(heightControl+2), style.Padding(0, 8), style.Justify(style.Start), style.Radius(radiusControl), style.Cursor(style.CursorPointer)).Label(text)
	fill, color := style.Transparent, uikit.SecondaryInk(ink)

	switch {
	case selected:
		fill, color = selectionFill(style.Palette.Accent), style.Palette.Accent
	default:
		b.Style(style.Hover(style.Background(style.Palette.SurfaceHover), style.TextColor(style.Palette.Text)))
	}

	b.Style(style.Background(fadeColor(b, "row-fill", fill))).Style(style.TextColor(color))
	return b.Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Gap(gapField), style.Align(style.Center)).Children(func() {
			rail := ui.Box().Style(style.Width(3), style.Height(13), style.NoShrink(true), style.Radius(2))
			if selected {

				rail.Style(style.Background(color))
			}
			glyph := ui.Text(text).Style(style.FontSize(fsSmall), style.TextColor(color), style.SingleLine(true))
			if selected {

				glyph.Style(style.FontWeight(600))
			}
		})
	})
}

func iconButton(id, tip, name string, fn func()) ui.Element {
	return iconButtonSized(id, tip, name, 30, iconNormal, fn)
}

func iconAction(id, tip, name string, size float32, fn func()) ui.Element {
	return iconButtonSized(id, tip, name, size, iconNormal, fn)
}

func mutedIconAction(id, tip, name string, size float32, fn func()) ui.Element {
	return iconButtonSized(id, tip, name, size, iconQuiet, fn)
}

func railIcon(name string, size float32) ui.Element {

	if icon := originalRailIcons[name]; icon != nil {
		return ui.Icon(icon).Style(style.Width(size), style.Height(size), style.NoShrink(true))
	}
	return iconGlyph(name, size).Style(style.NoShrink(true))
}

// railNavigationButton keeps the collapsed icon slot separate from the
// expanded label row, matching main's 20px glyph and centered 34px badge.
func railNavigationButton(id, label, iconName string, expanded, active bool, trailing func(), ink ...style.Color) ui.Element {
	return navItem(id, label, iconName, expanded, active, trailing, ink...)
}

func railToggleButton(id, tip, name string, fn func(), ink ...style.Color) ui.Element {
	b := uikit.Tooltip(ui.ButtonBase().Key(id).Style(style.Width(heightRailItemCollapsed), style.Height(heightRailItemCollapsed), style.AlignSelf(style.Center), style.Align(style.Center), style.Justify(style.Center), style.Radius(radiusRailBadge)).
		Label(tip), tip).Style(style.TextColor(uikit.SecondaryInk(ink))).Style(style.Cursor(style.CursorPointer)).OnClick(fn)
	b.Style(style.Background(style.Transparent), style.Hover(style.Background(style.Palette.SurfaceHover)))
	return b.Children(func() { iconGlyph(name, sizeRailToggleIcon).Style(style.NoShrink(true)) })
}

func iconGlyph(name string, size float32) ui.Element {
	icon := icons[name]
	if original := originalRailIcons[name]; original != nil {
		icon = original
	}
	e := ui.Icon(icon)
	if e.Valid() {

		e.Style(style.Width(size), style.Height(size))
	}
	return e
}

// ---- Surfaces ------------------------------------------------------------

// Menu panels scroll as a whole, so a leading or trailing group of rows has to
// hold itself in place instead of travelling with the list. The panel keeps its
// padding inside the scrolling box, so each group reaches across that padding
// with a negative margin and puts the same inset back inside itself. Without
// the overlap the rows sliding underneath would show through the padding as a
// strip beside the pinned group, and the group's own rows would not move.
func menuPinnedTop() ui.Element {
	pad := uikit.MenuPanelPadding
	return ui.Column().Style(style.Width(style.Fill), style.Position(style.Sticky), style.Top(pad), style.Margin(-pad, 0, 0, 0), style.Padding(pad, 0, 0, 0), style.Background(style.Palette.
		Surface))
}

func menuPinnedBottom() ui.Element {
	pad := uikit.MenuPanelPadding
	return ui.Column().Style(style.Width(style.Fill), style.Position(style.Sticky), style.Bottom(pad), style.Margin(0, 0, -pad, 0), style.Padding(0, 0, pad, 0), style.Background(style.Palette.
		Surface))
}

func card(key any, build func()) ui.Element {
	return uikit.Card(key, padCard, radiusCard, build)
}

func (a *desktop) settingsCard(key any, title, note string, build func()) ui.Element {
	return uikit.FormCard(key, title, note, build, a.secondaryInk()).Style(style.MaxWidth(settingsMaxWidth))
}

func (a *desktop) settingsRow(key any, title, note string, width float32, build func() ui.Element) ui.Element {
	return uikit.FormRow(key, title, note, width, build, a.secondaryInk())
}

func (a *desktop) settingsSwitch(key, title, note string, value *bool) ui.Element {
	return a.settingsRow(key, title, note, 40, func() ui.Element {

		return uikit.Switch(value, title).Key("switch")
	})
}

// rowCard is the hover-highlighted list row the original used for plugins,
// skills, SSH nodes and model cards.
func rowCard(key any, build func()) ui.Element {
	return uikit.RowCard(key, padRow, radiusCard, build)
}

func divider() { uikit.Divider() }

func pageHeader(title, subtitle string, actions func()) {
	uikit.PageHeader(title, subtitle, actions)
}

func emptyState(title, detail string, ink ...style.Color) {
	uikit.EmptyState(title, detail, ink...)
}

func busyRow(s string, ink ...style.Color) {
	uikit.BusyRow(s, ink...)
}

// noticeTone maps the tone words the call sites use onto the kit's tones.
func noticeTone(tone string) uikit.NoticeTone {
	switch tone {
	case "error":
		return uikit.NoticeDanger
	case "warn":
		return uikit.NoticeWarn
	case "ok":
		return uikit.NoticeOK
	case "info":
		return uikit.NoticeInfo
	}
	return uikit.NoticeNeutral
}

// notice is the coloured banner used for errors, warnings and hints.
func notice(tone, message string, ink ...style.Color) {
	uikit.Notice(noticeTone(tone), message, ink...)
}

// ---- Controls ------------------------------------------------------------

func fieldLabel(s string)                    { uikit.FieldLabel(s) }
func fieldNote(s string, ink ...style.Color) { uikit.FieldNote(s, ink...) }

// fieldLabelRequired marks a field the form cannot be saved without. The marker
// comes from the kit, so every page shows it the same way.
func fieldLabelRequired(s string) { uikit.FieldLabelRequired(s) }

// fieldRowRequired is fieldRow for a value without which the entry is useless:
// the label carries the kit's required marker and still names the control, so a
// click focuses it and assistive technology reads the same name.
func fieldRowRequired(id, name string, value *string) {
	ui.Column().Key("field-"+id).Style(style.Gap(gapTight), style.JustifySelf(style.Stretch), style.AlignSelf(style.Stretch), style.MinWidth(0), style.NoShrink(true)).Children(func() {
		label := uikit.FieldLabelRequired(name)
		uikit.Input(value).Placeholder(fieldExample(id, name)).Style(style.Width(style.Fill)).Style(style.MinWidth(0)).Style(style.FontSize(fsBody)).LabelledBy(label)
	})
}

// fieldRowRequiredPassword is fieldRowRequired for a secret the form cannot be
// saved without.
func fieldRowRequiredPassword(id, name string, value *string) {
	ui.Column().Key("field-"+id).Style(style.Gap(gapTight), style.JustifySelf(style.Stretch), style.AlignSelf(style.Stretch), style.MinWidth(0), style.NoShrink(true)).Children(func() {
		label := uikit.FieldLabelRequired(name)
		uikit.PasswordInput(id, name, value, fieldExample(id, name)).Style(style.Width(style.Fill)).LabelledBy(label)
	})
}

// fieldRow is a labelled text field. ui.Field owns the label: it names the
// control for assistive technology and focuses it when clicked, which a hand
// written Text above the input never did.
func fieldRow(id, name string, value *string, password bool) {
	ui.Field(name, func() {
		if password {
			uikit.PasswordInput(id, name, value, fieldExample(id, name)).Style(style.Width(style.Fill))
		} else {
			uikit.Input(value).Placeholder(fieldExample(id, name)).Style(style.Width(style.Fill)).Style(style.MinWidth(0)).Style(style.FontSize(fsBody))
		}
	}).Key("field-"+id).
		Style(style.JustifySelf(style.Stretch), style.AlignSelf(style.Stretch), style.MinWidth(0), style.NoShrink(true))
}

func textField(id, placeholder, name string, value *string) ui.Element {

	return uikit.TextField(value, placeholder).Key(id).Label(name)
}

func textArea(id, name, placeholder string, value *string, height float32) ui.Element {

	return uikit.TextArea(value, placeholder, height).Key(id).Label(name)
}

// tabStrip is one scrollable strip of tabs: where it shows them, and the
// press dragging it.
type tabPosition struct {
	id       string
	x, width float32
}

type tabReorderMotion struct {
	offset    float32
	startedAt time.Time
	armed     bool
}

type tabStrip struct {
	scroll            *ui.ScrollState
	gesture           uikit.TabGesture
	reorderFrom       string
	reorderTarget     string
	reorderIndex      int
	reorderIndexValid bool
	pressID           string
	pressDX           float32
	pressDY           float32
	positions         []tabPosition
	reorderMotions    map[string]tabReorderMotion
}

// tabWheelStep scales a wheel's notches along a strip: a notch moves a page
// down by a few lines, while a strip is as long as it has tabs, so 1:1
// crawls. A touchpad's pixels go as they come.
const tabWheelStep = 3

// tabPan is how a drag moves the strip: a drag follows the pointer, so the
// offset lands in the frame after the one that asked for it.
var tabPan = ui.Animation{Duration: time.Millisecond}

// tabScroller scrolls the tab strip sideways. MyGo turns the wheel on the axis
// its notches point at, so a strip that scrolls only sideways ignored the wheel
// unless Shift was held. The tracked offset turns the plain wheel sideways here,
// and hands the wheel on to the page once the strip has nowhere left to go.
// ScrollbarInsets keeps the thumb below its clipped parent.
func tabScroller(s *tabStrip) ui.Element {
	e := ui.ScrollView().Style(style.Direction(style.Horizontal), style.Overflow(style.ScrollX)).ScrollbarInsets(style.Pad(0, 0, -20, 0))
	if s == nil {
		return e
	}
	st := s.scrollState()

	return e.TrackScroll(st).OnScroll(func(ev ui.ScrollEvent) bool {
		// A strip that fits, and one at either end, leaves the wheel to the
		// page around it.

		if ev.DY == 0 || ev.DX != 0 || ev.Mods&ui.Shift != 0 || st.MaxX() <= 0 {
			return false
		}
		step := ev.DY
		if !ev.Precise {
			step *= tabWheelStep
		}
		to := max(float32(0), min(st.X()+step, st.MaxX()))
		if to == st.X() {
			return false
		}
		st.ScrollTo(to, st.Y(), ui.Smooth)
		return true
	})
}

// tabStripOf is the strip known by id. It lives on the desktop so two strips,
// or two windows in a test, never share a place.
func (a *desktop) tabStripOf(id string) *tabStrip {
	if a.tabStrips == nil {
		a.tabStrips = map[string]*tabStrip{}
	}
	s := a.tabStrips[id]
	if s == nil {
		s = &tabStrip{}
		a.tabStrips[id] = s
	}
	return s
}

// pan moves the strip with the press dragging it, when it has somewhere to go:
// a strip that fits stays put whatever the pointer does.
func (s *tabStrip) pan() {
	defer func() { s.gesture.DX, s.gesture.DY = 0, 0 }()
	if s.scrollState().MaxX() <= 0 || s.gesture.DX == 0 {
		return
	}
	// The tabs follow the pointer: it moves right, they show earlier.
	st := s.scrollState()
	st.ScrollTo(st.X()-s.gesture.DX, st.Y(), tabPan)
}

func (a *desktop) scrollTabs(id string, selected *int, changed func(), labels ...string) {
	a.scrollTabsStyle(id, selected, uikit.TabOptions{Style: uikit.DefaultTabStyle}, changed, labels...)
}

func (a *desktop) scrollSubTabs(id string, selected *int, changed func(), labels ...string) {
	a.scrollTabsStyle(id, selected, uikit.TabOptions{Style: uikit.DefaultTabStyle, Secondary: true}, changed, labels...)
}

func (a *desktop) scrollTabsStyle(id string, selected *int, o uikit.TabOptions, changed func(), labels ...string) {
	strip := a.tabStripOf(id)
	strip.gesture.OnMove = strip.pan
	o.Gesture = &strip.gesture
	ui.Box().Key(id).Style(style.Width(style.Fill), style.Overflow(style.Clip)).Children(func() {
		tabScroller(strip).Style(style.Width(style.Fill)).Children(func() {
			uikit.TabsWithOptions(selected, o, labels...).Key("tabs").OnChange(changed)
		})
	})
}

// segmentedInk is segmented with the palette's secondary-text tone.
func segmentedInk(id string, selected *int, ink style.Color, labels ...string) ui.Element {

	return uikit.SegmentedInk(selected, []style.Color{ink}, labels...).Key(id).Label(labels[0]).Style(style.Cursor(style.CursorPointer))
}

// ---- Pills and status ----------------------------------------------------

func chip(text string, fg, fill style.Color) ui.Element {
	return uikit.Tag(text, fg, fill)
}

func neutralChip(text string) ui.Element {
	return pill(text, pillNeutral)
}

func accentChip(text string) ui.Element {
	return pill(text, pillAccent)
}

func statusTone(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "connected", "success", "completed", "done", "ok", "approved", "signedin", "low":
		return "ok"
	case "warn", "warning", "connecting", "running", "pending", "in_progress", "waiting", "queued", "partial":
		return "warn"
	case "error", "failed", "failure", "timeout", "invalid", "cancelled", "canceled", "high", "danger", "denied":
		return "error"
	}
	return "idle"
}

func toneColor(status string, ink ...style.Color) style.Color {
	switch statusTone(status) {
	case "ok":
		return style.Palette.Success
	case "warn":
		return style.Palette.Warning
	case "error":
		return style.Palette.Danger
	}
	return uikit.SecondaryInk(ink)
}

func statusDot(status string) ui.Element {
	return pillDot(pillToneOf(status))
}

// pillToneOf maps a status string onto the shared badge tones.
func pillToneOf(status string) pillTone {
	switch statusTone(status) {
	case "ok":
		return pillOK
	case "warn":
		return pillWarn
	case "error":
		return pillDanger
	}
	return pillNeutral
}

func statusBadge(text, status string) ui.Element {
	return pill(text, pillToneOf(status))
}

// ---- Dialog scaffolding --------------------------------------------------

// modalBackdrop dims the window behind every dialog.
func modalBackdrop(backdrop ui.Element) {

	backdrop.Style(style.Background(style.RGBA(0, 0, 0, 0.48))).Style(uikit.PopupTransition())
}

// modalPanelChrome styles a dialog panel; favours a shared look with one
// call. The Transition tracks the panel by its position among the overlay
// children, which is stable: each dialog's panel is its overlay's content.
func modalPanelChrome(panel ui.Element, width float32) {
	uikit.DialogPanel(panel, width)
}

func (a *desktop) modalCard(open *bool, width float32, build func(), onDismiss ...func()) {
	size := ui.Current().Size()
	ui.DialogBase(a.surfaceSignal(open, onDismiss...), func(backdrop, panel ui.Element) {
		modalBackdrop(backdrop)
		modalPanelChrome(panel, width)

		ui.ScrollView().Style(style.MaxHeight(func() float32 { return max(120, size.Get().Height-92) })).Children(func() {
			ui.Column().Style(style.Gap(gapSection)).Selectable().Children(build)
		})
	})
}

// formDialog pins the title and actions while only the form body scrolls.
func (a *desktop) formDialog(open *bool, width, preferredHeight float32, title, subtitle string, body, actions func(), onClose ...func()) {
	c := ui.Current()

	_, h := c.Size().Get().Width, c.Size().Get().Height
	ui.DialogBase(a.surfaceSignal(open, onClose...), func(backdrop, panel ui.Element) {
		modalBackdrop(backdrop)
		modalPanelChrome(panel, width)

		panel.Style(style.Height(min(max(preferredHeight, h*0.65), max(240, h*0.88))))
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Selectable().Children(func() {

			ui.Row().Style(style.NoShrink(true), style.Gap(gapField), style.Align(style.Center)).Style(style.Padding(8, 8, 10)).Children(func() {
				ui.Column().Style(style.Grow(1), style.Gap(2)).Children(func() {
					ui.Text(title).Style(style.FontSize(fsDialogTitle), style.FontWeight(style.Bold))
					if subtitle != "" {
						fieldNote(subtitle)
					}
				})
				iconAction("dialog-close-"+title, locales.Text("关闭"), "close", 24, func() {
					a.setSurface(open, false)
					if len(onClose) > 0 {
						onClose[0]()
					}
				})
			})
			ui.ScrollView().Style(style.Grow(1), style.MinHeight(0)).Children(func() {

				ui.Column().Style(style.Width(style.Fill), style.MinWidth(0), style.Gap(16)).Style(style.Padding(0, 8, 10)).Children(body)
			})

			ui.Row().Style(style.NoShrink(true), style.Gap(gapField), style.Justify(style.End)).Style(style.Padding(10, 8, 8)).Children(actions)
		})
	})
}

func modalTitle(title, subtitle string) {
	ui.Row().Style(style.Align(style.Center)).Children(func() {
		ui.Column().Style(style.Gap(2)).Children(func() {
			ui.Text(title).Style(style.FontSize(fsDialogTitle), style.FontWeight(style.Bold))
			if subtitle != "" {
				fieldNote(subtitle)
			}
		})
		ui.Spacer()
	})
}

func modalActions(build func()) {
	ui.Row().Style(style.Gap(gapField), style.Justify(style.End)).Children(build)
}

// ---- Composite layout helpers -------------------------------------------

func kv(key, value string, ink ...style.Color) {
	ui.Row().Style(style.Gap(gapField)).Children(func() {
		ui.Box().Style(style.Width(96)).Children(func() { ui.Text(key).Style(style.FontSize(fsSmall), style.TextColor(uikit.SecondaryInk(ink))) })
		ui.Text(value).Style(style.FontSize(fsSmall)).Selectable()
	})
}

// codeBlock renders read-only monospaced content with an optional line cap.
// The 150px collapsed cap mirrors main's .tool-body so collapsed previews
// stop at the same height in both clients.
func codeBlock(id, content string, maxHeight float32, ink ...style.Color) {
	if maxHeight <= 0 {
		maxHeight = 240
	}
	toolCodeWindowHeight(id, content, true, "", maxHeight, true, ink...)
}

// inlineError is the recurring red detail line under failed operations.
func inlineError(id, message string) {
	if message == "" {
		return
	}

	uikit.ErrorText(message).Key(id).Style(style.FontSize(fsTiny))
}

// ---- Shared derivations --------------------------------------------------

func enabledBuiltinToolCount(tools []backend.ToolDefinitionSummary) int {
	n := 0
	for _, tool := range tools {
		if tool.Source == "built-in" && tool.Enabled {
			n++
		}
	}
	return n
}

// popoverPanel and popoverItem keep application menus consistent with the
// selected palette instead of relying on the operating system's menu theme.
func (a *desktop) popoverPanel(anchor ui.Element, open *bool, width float32, build func()) {
	ui.PopoverBase(anchor, a.surfaceSignal(open), func(panel ui.Element) {
		popoverChrome(panel, width)

		panel.Style(style.Direction(style.Vertical)).Style(uikit.PopupTransition())
		ui.Column().Style(style.Width(style.Fill)).Children(build)
	})
}

// Menu triggers reuse the same action chrome as ordinary buttons; MyGo owns
// their open state, keyboard navigation, selection and popup dismissal.
func iconMenu(key, label, icon string, size, width float32, build func(*ui.MenuParts), ink ...style.Color) ui.Element {

	return uikit.MenuButton(nil, uikit.MenuOptions{Width: width}, func(b ui.Element) {
		uikit.IconButtonOn(b, label, iconImage(icon), max(size, iconButtonMinHit), size*uikit.IconGlyphScale, uikit.IconQuiet, ink...)
	}, build).Key(key)

}

func disclosureMenu(key, label string, kind disclosureKind, width float32, locked bool, build func(*ui.MenuParts)) ui.Element {

	return uikit.MenuButton(nil, uikit.MenuOptions{Width: width}, func(b ui.Element) {
		disclosureOn(b, label, kind, "chevrondown").Disabled(locked)
	}, build).Key(key)

}

// popoverChrome styles a popover panel; cascading flyouts share it with popoverPanel.
func popoverChrome(panel ui.Element, width float32) {
	uikit.MenuPanel(panel, uikit.MenuOptions{Width: width})
}

// Non-menu information panels keep their ordinary action, but share the
// menu's visual row content instead of maintaining a second rendering path.
func popoverItem(key, text, detail string, selected bool, action func(), ink ...style.Color) {
	uikit.MenuItemOn(ui.ButtonBase().Key(key), text, uikit.MenuItemOptions{Selected: selected, Subtitle: detail}, ink...).OnClick(action)
}

func windowAction(id, tip, icon string, background style.Color, action func(), ink ...style.Color) ui.Element {
	return windowButton(id, tip, icon, background, icon == "close", action, ink...)
}

func footerBadge(id, name, value string, color style.Color, tip string, action func(), ink ...style.Color) ui.Element {
	c := ui.Current()
	b := uikit.Tooltip(ui.ButtonBase().Key(id).Style(style.Height(22), style.Padding(1, 6), style.Radius(11)).Label(tip), tip).Style(style.Cursor(style.CursorPointer)).OnClick(action)
	b.Style(style.Background(surfaceFill()), style.Hover(style.Background(style.Palette.SurfaceHover)))
	b.Children(func() {
		ui.Row().Style(style.Gap(gapTight)).Children(func() {

			ui.Box().Style(style.Padding(1, 4), style.Radius(6), style.Background(c.Theme().Surface.Mix(color, 0.18))).Children(func() {
				ui.Text(name).Style(style.FontSize(fsTiny), style.FontWeight(style.Bold), style.TextColor(color))
			})
			ui.Text(value).Style(style.FontSize(fsTiny), style.TextColor(uikit.SecondaryInk(ink)))
		})
	})
	return b
}

func (a *desktop) popupFlag(key string) *bool {
	if a.popupFlags == nil {
		a.popupFlags = map[string]*bool{}
	}
	if a.popupFlags[key] == nil {
		a.popupFlags[key] = new(bool)
	}
	return a.popupFlags[key]
}

func (a *desktop) linkMenu(key string, links [][2]string) {
	c := ui.Current()

	services := c
	disclosureMenu(key+"-button", locales.Text("市场"), disclosureFlat, 240, false, func(m *ui.MenuParts) {
		for _, entry := range links {
			entry := entry
			uikit.MenuItem(m, entry[1], entry[0], uikit.MenuItemOptions{}, a.secondaryInk()).OnClick(func() {
				services.OpenURL(entry[1])
			})
		}
	})
}

func fieldExample(id, name string) string {
	switch {
	case strings.Contains(id, "url"):
		return "https://api.example.com/v1"
	case strings.Contains(id, "key"):
		return "sk-…"
	case strings.Contains(id, "user"):
		return "root"
	case strings.Contains(id, "alias"):
		return locales.Text("例如：开发服务器")
	case strings.Contains(id, "host"):
		return "192.168.1.10"
	case strings.Contains(id, "port"):
		return "22"
	case strings.Contains(id, "command"):
		return "npx -y @modelcontextprotocol/server-filesystem"
	case strings.Contains(id, "name"):
		return locales.Text("例如：我的配置")
	case strings.Contains(id, "model"):
		return "provider/model-name"
	default:
		return locales.Text("请输入") + name
	}
}

// Card actions stay quiet until hover, selection or keyboard interaction.
func cardFlat(s string) ui.Element {

	return uikit.Action(s, uikit.ActionOptions{Style: uikit.Quaternary, Small: true}).Key("card-action-" + s)
}
func cardFlatBusy(s string, loading bool) ui.Element {

	return uikit.Action(s, uikit.ActionOptions{Style: uikit.Quaternary, Small: true, Loading: loading, LoadingOverlay: true}).Key("card-action-" + s)
}
func cardDanger(s string) ui.Element {

	return uikit.Action(s, uikit.ActionOptions{Style: uikit.Quaternary, Tone: uikit.Error, Small: true}).Key("card-action-" + s)
}

// disclosureIcon uses a stable slot before folding labels, without changing on hover.
func disclosureIcon(name string, ink style.Color) {
	iconGlyph(name, 15).Style(style.NoShrink(true), style.TextColor(ink)).Unselectable().PassThrough(true).Label(locales.Text("折叠图标 ") + name)
}

// Transcript navigation stays subordinate to the conversation content.
func transcriptAction(key, label string, icons ...string) ui.Element {
	icon := ""
	if len(icons) > 0 {
		icon = icons[0]
	}
	b, text := buttonParts(key, label, btnGhost, true, icon)
	text.Style(style.FontSize(fsTiny)).Style(style.TextColor(uikit.SecondaryInk(nil)))
	return b.Style(style.Height(24)).Style(style.Padding(2, 4))
}

// Bind a surface's lifetime to its native open signal. The form model still
// owns the draft; an Escape/outside dismissal can run its existing cleanup.
func (a *desktop) surfaceSignal(open *bool, onDismiss ...func()) *ui.Signal[bool] {
	value := ui.NewSignal(*open)
	if a.surfaceOpen == nil {
		a.surfaceOpen = make(map[*bool]*ui.Signal[bool])
	}
	a.surfaceOpen[open] = value
	ui.OnCleanup(func() {
		if a.surfaceOpen[open] == value {
			delete(a.surfaceOpen, open)
		}
	})
	ui.Watch(value.Get, func(show, _ bool) {
		if !show && *open {
			*open = false
			if len(onDismiss) != 0 && onDismiss[0] != nil {
				onDismiss[0]()
			}
		}
	})
	return value
}

func (a *desktop) setSurface(open *bool, show bool) {
	*open = show
	if value := a.surfaceOpen[open]; value != nil {
		value.Set(show)
	}
}

// Hover-dependent descendants use the parent's native hover and focus state.
func hoverOrFocus(el ui.Element) func() bool {
	hover := ui.NewSignal(false)
	el.OnHover(hover.Set)
	return func() bool { return hover.Get() || el.FocusWithin() }
}

func indexRows(n int) []int {
	rows := make([]int, n)
	for i := range rows {
		rows[i] = i
	}
	return rows
}

func secondClock() func() time.Time {
	c := ui.Current()
	now := ui.NewSignal(c.Now())
	var cancel func()
	var tick func()
	tick = func() {
		cancel = c.After(time.Second, tick)
		now.Set(c.Now())
	}
	cancel = c.After(time.Second, tick)
	ui.OnCleanup(func() { cancel() })
	return now.Get
}

func (s *tabStrip) scrollState() *ui.ScrollState {
	if s.scroll == nil {
		s.scroll = ui.NewScrollState()
	}
	return s.scroll
}
