package uikit

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const activityHeaderHeight float32 = 24

// ActivityHeader is the compact, borderless event row. The caller owns the
// children, status meaning, accessibility label and any disclosure action.
func ActivityHeader(key any, label string, interactive bool) ui.Element {
	var row ui.Element
	if interactive {
		row = ui.ButtonBase().Style(s.Cursor(s.CursorPointer))
	} else {
		row = ui.Row().Style(s.NoShrink(true))
	}
	return row.Key(key).Label(label).Style(s.Width(s.Fill), s.MinWidth(0), s.Height(activityHeaderHeight), s.Gap(GapTight), s.Align(s.Center), s.Justify(s.Start))
}

// ActivityTreeMotion belongs to a mounted standalone row, outside its
// replaceable content. A tree mounted from history needs no motion.
type ActivityTreeMotion struct {
	offset, fade *ui.Animated
}

func NewActivityTreeMotion() *ActivityTreeMotion {
	// Give the original row time to clear the title before it fades in.
	fade := ShortGlide()
	fade.Delay = fade.Duration / 2
	fade.Duration -= fade.Delay
	return &ActivityTreeMotion{
		offset: ui.NewAnimated(-(activityHeaderHeight + GapTight), ShortGlide()),
		fade:   ui.NewAnimated(0, fade),
	}
}

// Promote moves the entire scroll viewport so its clip follows the first
// branch. Only the new header and additional branches should use added.
func (m *ActivityTreeMotion) Promote() (viewport, added s.Attr) {
	if m == nil {
		return
	}
	if m.fade.Target() == 0 {
		m.offset.Set(0)
		m.fade.Set(1)
	}
	return ui.LivePose(ui.AnimatedPose{Y: m.offset}), ui.LiveOpacity(m.fade)
}

// ActivityBranchHeader keeps standalone titles full height. Indented rows
// leave room for the sibling gap in ActivityTreeStyle instead of padding twice.
func ActivityBranchHeader(key any, label string, inset, trailing, gap float32) ui.Element {
	row := ActivityHeader(key, label, true).Style(s.Gap(gap))
	if inset > 0 {
		return row.Style(s.Height(activityHeaderHeight-ActivityTreeGap), s.Padding(0, trailing, 0, inset))
	}
	return row.Style(s.Padding(1, trailing, 1, inset))
}

// ActivityShine preserves a sweep across replacement of a running row by its result.
// A zero Start is static; a zero Until means the tool is still running.
type ActivityShine struct {
	Start, Until time.Time
}

// Finish retains only a sweep already underway, through its final frame.
func (a ActivityShine) Finish(now time.Time) ActivityShine {
	if a.Start.IsZero() || !a.Until.IsZero() {
		return a
	}
	elapsed := max(0, now.Sub(a.Start))
	phase := elapsed % ActivityShineCycle
	if phase >= ActivityShineSweep {
		return ActivityShine{}
	}
	a.Until = now.Add(ActivityShineSweep - phase)
	return a
}

func (a ActivityShine) Active(now time.Time) bool {
	return !a.Start.IsZero() && (a.Until.IsZero() || now.Before(a.Until))
}

// ActivityTitle displays a non-wrapping event name; ActivitySummary clips the
// detail to its available space and exposes the full content on hover.
func ActivityTitle(text string, ink s.Color) ui.Element {
	return ActivityLiveTitle(text, ink, ActivityShine{})
}

// ActivityLiveTitle keeps the operation label's layout and accessibility intact.
func ActivityLiveTitle(text string, ink s.Color, shine ActivityShine) ui.Element {
	return ActivityLiveText(text, ink, shine, s.Of(s.FontSize(FontSubtitle), s.NoShrink(true), s.LineHeight(1.4), s.NoWrap(true)))
}

// ActivityLiveText sweeps a gentle highlight across the actual glyphs. It uses
// the native text layout for size/accessibility and paints only while visible.
func ActivityLiveText(text string, ink s.Color, shine ActivityShine, attrs s.Attr) ui.Element {
	label := ui.Text(text).Style(attrs, s.TextColor(ink))
	if text == "" || !shine.Active(ui.Current().Now()) {
		return label
	}
	return label.Style(s.TextColor(s.Transparent)).Draw(func(p *ui.Painter, r ui.Rect) {
		if r.W <= 0 || r.H <= 0 {
			return
		}
		layout := p.ShapeText(text, attrs, r.W)
		base := p.Theme().Resolve(ink)
		frame := shine.frame(p.Now(), p.ReduceMotion())
		frame.schedule(p)
		if frame.strength == 0 {
			p.Text(layout, r.X, r.Y, base)
			return
		}
		highlight := s.RGB(255, 255, 255)
		const halfWidth float32 = 24 // 48 DIP-wide highlight, independent of text length.
		width := max(1, min(layout.Width, r.W))
		center := frame.phase*(width+2*halfWidth) - halfWidth
		p.Clip(r, 0, func() {
			p.TextColored(layout, r.X, r.Y, base, func(i int) (s.Color, bool) {
				x, _, _ := layout.Caret(i)
				next, _, _ := layout.Caret(i + 1)
				distance := ((x+next)/2 - center) / halfWidth
				level := max(0, 1-distance*distance)
				return base.Mix(highlight, level*0.85*frame.strength), true
			})
		})
	})
}
func ActivitySummary(text, full string, ink s.Color) ui.Element {
	return ActivityLiveSummary(text, full, ink, ActivityShine{})
}
func ActivityLiveSummary(text, full string, ink s.Color, shine ActivityShine) ui.Element {
	label := ActivityLiveText(text, ink, shine, s.Of(s.FontSize(FontSubtitle), s.LineHeight(1.4), s.SingleLine(true), s.MinWidth(0), s.Shrink(1)))
	return OverflowTooltip(label, text, full)
}
func ActivityMetadata[V ui.StringValue](text V, size float32, ink s.Color) ui.Element {
	return ui.Text(text).Style(s.FontSize(size), s.TextColor(ink), s.NoShrink(true), s.NoWrap(true))
}

// ActivityGutter draws a marker to the left without reserving width.
func ActivityGutter(build func()) ui.Element {
	return ui.Box().Style(s.Position(s.Absolute), s.Left(-16), s.Top(0), s.Width(16), s.Height(s.Percent(100)), s.Align(s.Center), s.Justify(s.Center)).Children(build)
}

// ActivityStatus renders an accessible status mark. Active marks animate at
// paint time only, keeping layout unchanged and honoring reduced motion.
func ActivityStatus(label string, color s.Color, active bool) ui.Element {
	mark := ui.Box().Style(s.Width(16), s.Height(16), s.Align(s.Center), s.Justify(s.Center)).Label(label).Children(func() {
		if active {
			PulsingStatusDot(color, 6)
		} else {
			StatusDot(color, 6)
		}
	})
	return Tooltip(mark, label)
}
func PulsingStatusDot(color s.Color, size float32) ui.Element {
	return ui.Box().Style(s.Width(size), s.Height(size)).Draw(func(p *ui.Painter, r ui.Rect) {
		level := float32(0.75)
		if !p.ReduceMotion() {
			p.AnimationFrameRate(30)
			tri := float64(p.Now().UnixMilli()%1200) / 600
			if tri > 1 {
				tri = 2 - tri
			}
			t := float32(tri)
			if t < 0.5 {
				t = 4 * t * t * t
			} else {
				u := 2 - 2*t
				t = 1 - u*u*u/2
			}
			level = 0.3 + 0.7*t
		}
		p.Fill(r, color.Alpha(level), size/2)
	})
}

// ActivityTreeGap separates sibling details, not the title or the icons within a row.
const ActivityTreeGap float32 = 2

// ActivityTreeStyle lays out a full-width list of compact activity details.
func ActivityTreeStyle() s.Attr {
	return s.Of(s.Width(s.Fill), s.MinWidth(0), s.Gap(ActivityTreeGap))
}

// ActivityDetailStyle keeps branch labels and file paths at the same size.
// Callers choose the font family and whether long text wraps.
func ActivityDetailStyle() s.Attr {
	return s.Of(s.FontSize(FontSmall), s.MinWidth(0))
}

func BranchPrefix(last bool) string {
	if last {
		return "└─"
	}
	return "├─"
}

// BranchMarker is the compact monospace connector for a flat tree row.
func BranchMarker(prefix, font string, ink s.Color) ui.Element {
	return ui.Text(prefix).Style(ActivityDetailStyle(), s.Font(font), s.TextColor(ink), s.NoShrink(true))
}

// PathDetailRow renders a selectable one-line detail in a branch hierarchy.
func PathDetailRow(prefix, text, font string, inset float32, ink s.Color) ui.Element {
	return ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(0, 0, 0, inset), s.Gap(GapTight)).Children(func() {
		BranchMarker(prefix, font, ink)
		ui.Text(text).Style(ActivityDetailStyle(), s.Font(font), s.TextColor(ink), s.SingleLine(true)).Selectable()
	})
}

// CompactDetailRow preserves the fixed caption and truncates the value in
// narrow cards, with its full text available on hover.
func CompactDetailRow(label, value string, width float32, color s.Color) ui.Element {
	return ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(GapField), s.Align(s.Center)).Children(func() {
		ActivityMetadata(label, FontTiny, color).Style(s.Width(width))
		ui.Text(value).Style(s.FontSize(FontSmall), s.TextColor(color), s.Grow(1), s.MinWidth(0), s.SingleLine(true)).TooltipTruncated()
	})
}
