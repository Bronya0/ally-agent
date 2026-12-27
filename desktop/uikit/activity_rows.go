package uikit

import (
	"math"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// ActivityHeader is the compact, borderless event row. The caller owns the
// children, status meaning, accessibility label and any disclosure action.
func ActivityHeader(key any, label string, interactive bool) ui.Element {
	var row ui.Element
	if interactive {
		row = ui.ButtonBase().Style(s.Cursor(s.CursorPointer))
	} else {
		row = ui.Row().Style(s.NoShrink(true))
	}
	return row.Key(key).Label(label).Style(s.Width(s.Fill), s.MinWidth(0), s.Height(24), s.Gap(GapTight), s.Align(s.Center), s.Justify(s.Start))
}

// ActivityBranchHeader adds indentation and a compact padding to a clickable
// event row. An inset of zero keeps the caller's existing tree alignment.
func ActivityBranchHeader(key any, label string, inset, trailing, gap float32) ui.Element {
	return ActivityHeader(key, label, true).Style(s.Padding(1, trailing, 1, inset), s.Gap(gap))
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
	elapsed := now.Sub(a.Start) - ActivityShineDelay
	if elapsed < 0 {
		return ActivityShine{}
	}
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
		if p.ReduceMotion() {
			p.Text(layout, r.X, r.Y, base)
			return
		}
		now := p.Now()
		if !shine.Active(now) {
			p.Text(layout, r.X, r.Y, base)
			return
		}
		elapsed := now.Sub(shine.Start) - ActivityShineDelay
		if elapsed < 0 {
			p.Text(layout, r.X, r.Y, base)
			p.RepaintAfter(-elapsed)
			return
		}
		position := elapsed % ActivityShineCycle
		if position >= ActivityShineSweep {
			p.Text(layout, r.X, r.Y, base)
			p.RepaintAfter(ActivityShineCycle - position)
			return
		}
		p.AnimationFrameRate(24)
		strength := min(1, float32(elapsed)/float32(ActivityShineFade))
		phase := float32(position) / float32(ActivityShineSweep)
		highlight := s.RGB(25, 25, 25)
		if p.Theme().Dark {
			highlight = s.RGB(255, 255, 255)
		}
		width := max(layout.Width, 1)
		margin := float32(0.48) + r.H*0.25/width
		const slices = 4
		for slice := range slices {
			y0 := r.Y + r.H*float32(slice)/slices
			y1 := r.Y + r.H*float32(slice+1)/slices
			center := phase*(1+2*margin) - margin + (0.5-(float32(slice)+0.5)/slices)*r.H*0.5/width
			p.Clip(ui.Rect{X: r.X, Y: y0, W: r.W, H: y1 - y0}, 0, func() {
				p.TextColored(layout, r.X, r.Y, base, func(i int) (s.Color, bool) {
					x, _, _ := layout.Caret(i)
					next, _, _ := layout.Caret(i + 1)
					distance := float32(math.Abs(float64((x+next)/2/width - center)))
					distance /= 0.48
					level := max(0, 1-distance*distance)
					return base.Mix(highlight, level*0.85*strength), true
				})
			})
		}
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

// BranchMarker is the compact monospace connector for a flat tree row.
func BranchMarker(prefix, font string, ink s.Color) ui.Element {
	return ui.Text(prefix).Style(s.Font(font), s.FontSize(FontSmall), s.TextColor(ink), s.NoShrink(true))
}

// PathDetailRow renders a selectable one-line detail in a branch hierarchy.
func PathDetailRow(prefix, text, font string, inset float32, ink s.Color) ui.Element {
	return ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(0, 0, 0, inset), s.Gap(GapTight)).Children(func() {
		BranchMarker(prefix, font, ink)
		ui.Text(text).Style(s.Font(font), s.FontSize(FontSubtitle), s.LineHeight(1.4), s.TextColor(ink), s.MinWidth(0), s.SingleLine(true)).Selectable()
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
