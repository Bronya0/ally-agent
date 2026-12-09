// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestAvatarAnimationHasOneOwner(t *testing.T) {
	a := &desktop{prefs: defaultPrefs()}
	for _, enabled := range []bool{false, true, false} {
		a.prefs.Pet.Enabled = enabled
		welcome := a.avatarAnimationEnabled(avatarOnWelcome)
		pet := a.avatarAnimationEnabled(avatarOnPet)
		if welcome == pet || welcome == enabled {
			t.Fatalf("pet enabled %v: welcome=%v pet=%v", enabled, welcome, pet)
		}
	}
}

func TestAvatarPosesSharedAcrossPetWindowLifecycle(t *testing.T) {
	for _, style := range []string{"whale", "deepseek", "glm"} {
		a := &desktop{prefs: defaultPrefs(), avatarStyle: style}
		a.prefs.Avatar = style
		a.avatarPoses = decodeAvatarStyle(style)
		if a.avatarPoses["idle"] == nil || a.avatarPoses["sleeping"] == nil {
			t.Fatalf("%s is missing a shared idle or sleep pose", style)
		}
		if a.avatarPoses["pat"] == nil || a.avatarPoses["thinking"] == nil || a.avatarPoses["idle-blink"] == nil {
			t.Fatalf("%s is missing shared interaction poses", style)
		}
		if style == "whale" {
			if w, h := a.avatarPoses["sleeping"].Size(); w != 320 || h != 320 {
				t.Fatalf("whale sleeping pose does not match bust canvas: %dx%d", w, h)
			}
		}
		a.pet.working = map[string]bool{"run:background": true}
		idle := a.avatarPoses["idle"]
		a.closePet()
		if a.avatarPoses["idle"] != idle || a.avatarPose(time.Now(), false) != "thinking" {
			t.Fatalf("%s lost shared artwork or work state when the pet closed", style)
		}
		releaseAvatarPoses(a.avatarPoses)
	}
}

func TestWhaleBlinkBlendsAndRespectsReducedMotion(t *testing.T) {
	a := &desktop{prefs: defaultPrefs(), avatarStyle: "whale", avatarPoses: decodeAvatarStyle("whale")}
	defer releaseAvatarPoses(a.avatarPoses)
	now := time.UnixMilli(6500)
	for _, sample := range []struct {
		at       time.Duration
		min, max float32
	}{{0, 0, .01}, {160 * time.Millisecond, .99, 1}, {319 * time.Millisecond, 0, .02}} {
		_, opacity, blending := a.whalePoseBlend(now.Add(sample.at), "idle-blink", false)
		if !blending || opacity < sample.min || opacity > sample.max {
			t.Fatalf("blink at %s: blending=%v opacity=%f", sample.at, blending, opacity)
		}
	}
	if _, _, blending := a.whalePoseBlend(now.Add(160*time.Millisecond), "idle-blink", true); blending {
		t.Fatal("blink animation ignored reduced motion")
	}
	a.pet.pose, a.pet.poseUntil = "idle", now
	a.pet.lastActivity = now.Add(-10 * time.Minute)
	base, opacity, blending := a.whalePoseBlend(now.Add(110*time.Millisecond), "sleeping", false)
	if !blending || base != a.avatarPoses["idle"] || opacity < .49 || opacity > .51 {
		t.Fatalf("return to sleep was not blended: base=%v opacity=%f", base, opacity)
	}
}

func TestWelcomeAvatarRespondsWithoutChangingPetAffection(t *testing.T) {
	a := &desktop{prefs: defaultPrefs(), avatarStyle: "glm"}
	a.prefs.Pet.Enabled = false
	a.prefs.Avatar = "glm"
	a.avatarPoses = decodeAvatarStyle("glm")
	defer releaseAvatarPoses(a.avatarPoses)
	a.pet.lastActivity = time.Now()
	tt := ui.NewTester(func() {
		a.welcomeView(&conversation{})
	}, 900, 650)
	if err := tt.Click("欢迎页头像"); err != nil {
		t.Fatal(err)
	}
	if !a.petals || a.pet.pose != "pat" || len(a.prefs.Pet.Affection) != 0 {
		t.Fatal("welcome click must keep petals and show a pat without pet rewards")
	}
	a.prefs.Pet.Enabled = true
	a.pet.pose = ""
	tt.Frame()
	if err := tt.Click("欢迎页头像"); err != nil {
		t.Fatal(err)
	}
	if a.petals || a.pet.pose != "" {
		t.Fatal("a static welcome avatar should only toggle petals")
	}
}

func TestWelcomeSharesTaskAndRestPoses(t *testing.T) {
	a := &desktop{prefs: defaultPrefs()}
	now := time.Now()
	a.pet.lastActivity = now
	payload := map[string]any{"runId": "background", "sessionId": "no-open-tab"}
	a.applyEvent("run:start", payload)
	if got := a.avatarPose(now, false); got != "thinking" {
		t.Fatalf("welcome did not show work pose: %q", got)
	}
	a.applyEvent("run:done", payload)
	if got := a.avatarPose(time.Now(), false); got != "happy" {
		t.Fatalf("welcome did not show completion pose: %q", got)
	}
	if len(a.prefs.Pet.Affection) != 0 {
		t.Fatal("a disabled pet received a task reward")
	}
	a.pet.poseUntil = time.Time{}
	a.pet.lastActivity = now.Add(-6 * time.Minute)
	if got := a.avatarPose(now, false); got != "sleeping" {
		t.Fatalf("welcome did not show the rest pose: %q", got)
	}
}

// The petals overlay is its own retained region, so the decorative switch has
// to publish a revision or the mounted layer never sees the new value.
func TestPetalsToggleRebuildsTheOverlay(t *testing.T) {
	a := &desktop{prefs: defaultPrefs()}
	builds := 0
	tt := ui.NewTester(func() {
		a.viewRegion("petals", func() { builds++ })
	}, 240, 160)
	t.Cleanup(tt.Close)
	tt.Frame()
	before := builds

	a.togglePetals()
	tt.Frame()
	if !a.petals || builds != before+1 {
		t.Fatalf("toggling on: petals=%v builds=%d, want true and %d", a.petals, builds, before+1)
	}

	a.togglePetals()
	tt.Frame()
	if a.petals || builds != before+2 {
		t.Fatalf("toggling off: petals=%v builds=%d, want false and %d", a.petals, builds, before+2)
	}
}
