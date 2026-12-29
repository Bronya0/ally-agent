package uikit

import (
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/shader"
)

// ActivityLiveRichText keeps native shaping, inline icons and ellipsis. The
// supplied text function marks runs that share ActivityLiveText's sweep timing.
func ActivityLiveRichText(content func(text func(string, ActivityShine) ui.Element)) ui.Element {
	var runs []activityShineRun
	paragraph := ui.RichText(func() {
		content(func(text string, shine ActivityShine) ui.Element {
			label := ui.Text(text)
			if text != "" && shine.Active(ui.Current().Now()) {
				runs = append(runs, activityShineRun{bounds: label.LayoutBounds, shine: shine})
			}
			return label
		})
	})
	if len(runs) > 0 {
		paragraph.Effect(&activityRichTextShine{origin: paragraph.LayoutBounds, runs: runs})
		// Frame requests need Draw's element ownership; PaintEffect alone
		// has no drawing node to repaint in the native painter.
		paragraph.Draw(func(p *ui.Painter, _ ui.Rect) {
			origin := paragraph.LayoutBounds()
			for _, run := range runs {
				r := run.bounds()
				if r.H > 0 && r.W > 0 && r.X < origin.X+origin.W && r.X+r.W > origin.X {
					run.shine.frame(p.Now(), p.ReduceMotion()).schedule(p)
				}
			}
		})
	}
	return paragraph
}

type activityShineRun struct {
	bounds func() ui.Rect
	shine  ActivityShine
}

type activityRichTextShine struct {
	origin func() ui.Rect
	runs   []activityShineRun
}

var activityTextShine = shader.MustCompile(`package main
var Center float
var Strength float
func ColorEffect(pos vec2, color vec4) vec4 {
	distance := (pos.x - Center) / 24
	level := max(0, 1-distance*distance) * 0.85 * Strength
	return vec4(mix(color.rgb, vec3(color.a), level), color.a)
}`)

func (*activityRichTextShine) EffectMargin() ui.Point { return ui.Point{} }

func (fx *activityRichTextShine) PaintEffect(p *ui.Painter, box ui.Rect, content *ui.Bitmap, inset ui.Point) {
	if content == nil || box.W <= 0 || box.H <= 0 {
		return
	}
	w, h := content.Size()
	scale := p.Scale()
	dest := ui.Rect{X: box.X - inset.X/scale, Y: box.Y - inset.Y/scale, W: float32(w) / scale, H: float32(h) / scale}
	plain := func(clip ui.Rect) {
		if clip.W > 0 {
			p.Clip(clip, 0, func() {
				p.ImageRegion(content, ui.Rect{W: float32(w), H: float32(h)}, dest)
			})
		}
	}
	origin := fx.origin()
	left := box.X
	for _, run := range fx.runs {
		r := run.bounds()
		x := max(left, box.X+r.X-origin.X)
		right := min(box.X+box.W, box.X+r.X-origin.X+r.W)
		if r.H <= 0 || right <= x {
			continue
		}
		frame := run.shine.frame(p.Now(), p.ReduceMotion())
		if frame.strength == 0 {
			continue
		}
		plain(ui.Rect{X: left, Y: box.Y, W: x - left, H: box.H})
		p.Clip(ui.Rect{X: x, Y: box.Y, W: right - x, H: box.H}, 0, func() {
			activityTextShine.Effect(shader.Options{Uniforms: map[string]any{
				"Center":   x - box.X + frame.phase*(right-x+48) - 24,
				"Strength": frame.strength,
			}}).PaintEffect(p, box, content, inset)
		})
		left = right
	}
	plain(ui.Rect{X: left, Y: box.Y, W: box.X + box.W - left, H: box.H})
}

type activityShineFrame struct {
	phase, strength float32
	after           time.Duration
	animate         bool
}

func (a ActivityShine) frame(now time.Time, reduceMotion bool) activityShineFrame {
	if reduceMotion || !a.Active(now) {
		return activityShineFrame{}
	}
	elapsed := now.Sub(a.Start) - ActivityShineDelay
	if elapsed < 0 {
		return activityShineFrame{after: -elapsed}
	}
	position := elapsed % ActivityShineCycle
	if position >= ActivityShineSweep {
		return activityShineFrame{after: ActivityShineCycle - position}
	}
	return activityShineFrame{
		animate:  true,
		phase:    float32(position) / float32(ActivityShineSweep),
		strength: min(1, float32(elapsed)/float32(ActivityShineFade)),
	}
}

func (f activityShineFrame) schedule(p *ui.Painter) {
	if f.after > 0 {
		p.RepaintAfter(f.after)
	} else if f.animate {
		p.AnimationFrameRate(24)
	}
}
