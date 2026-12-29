package uikit

import (
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestActivityRichTextSchedulesShineFrames(t *testing.T) {
	var start time.Time
	tt := ui.NewTester(func() {
		start = ui.Current().Now()
		ActivityLiveRichText(func(text func(string, ActivityShine) ui.Element) {
			ui.Text("1. ")
			text("Checking project configuration", ActivityShine{Start: start})
		}).Style(s.FontSize(FontSmall), s.SingleLine(true))
	}, 360, 60)
	t.Cleanup(tt.Close)
	before := tt.Stats().Frames
	tt.Advance(ActivityShineDelay + ActivityShineSweep/2)
	if frames := tt.Stats().Frames - before; frames <= 2 {
		t.Fatalf("shine did not schedule successive frames: %d", frames)
	}
}

func TestActivityShineFrame(t *testing.T) {
	start := time.Unix(100, 0)
	live := ActivityShine{Start: start}
	for _, tc := range []struct {
		name    string
		shine   ActivityShine
		elapsed time.Duration
		reduce  bool
		want    activityShineFrame
	}{
		{name: "static", elapsed: ActivityShineDelay},
		{name: "delay", shine: live, elapsed: ActivityShineDelay / 2, want: activityShineFrame{after: ActivityShineDelay / 2}},
		{name: "first frame schedules animation", shine: live, elapsed: ActivityShineDelay, want: activityShineFrame{animate: true}},
		{name: "sweep", shine: live, elapsed: ActivityShineDelay + ActivityShineSweep/2, want: activityShineFrame{phase: 0.5, strength: 1, animate: true}},
		{name: "rest", shine: live, elapsed: ActivityShineDelay + ActivityShineSweep, want: activityShineFrame{after: ActivityShineCycle - ActivityShineSweep}},
		{name: "next sweep", shine: live, elapsed: ActivityShineDelay + ActivityShineCycle, want: activityShineFrame{strength: 1, animate: true}},
		{name: "reduce motion", shine: live, elapsed: ActivityShineDelay + ActivityShineSweep/2, reduce: true},
		{name: "completion tail", shine: live.Finish(start.Add(ActivityShineDelay + ActivityShineSweep/2)), elapsed: ActivityShineDelay + ActivityShineSweep*3/4, want: activityShineFrame{phase: 0.75, strength: 1, animate: true}},
		{name: "completion stops", shine: live.Finish(start.Add(ActivityShineDelay + ActivityShineSweep/2)), elapsed: ActivityShineDelay + ActivityShineSweep},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.shine.frame(start.Add(tc.elapsed), tc.reduce); got != tc.want {
				t.Fatalf("frame = %+v, want %+v", got, tc.want)
			}
		})
	}
	fading := live.frame(start.Add(ActivityShineDelay+ActivityShineFade/2), false)
	if fading.strength != 0.5 || !fading.animate || fading.phase <= 0 {
		t.Fatalf("fade did not advance: %+v", fading)
	}
}
