// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"fmt"
	"strings"
	"time"

	"ally-dev/desktop/uikit"
	"ally-dev/locales"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/video"
)

// A workspace owns its player until the preview is replaced or closed. All
// player operations and timer results run on the UI thread.
type nativeVideoPreview struct {
	player          *ui.VideoPlayer
	timer           *time.Timer
	generation      uint64
	watchGeneration uint64
	ended           bool
	paused          bool
	destroyed       bool
	// position feeds the progress bar and the clock, in seconds. The poll below
	// publishes it, so both keep moving while the video plays.
	position *ui.Signal[float64]
	muted    *ui.Signal[bool]
	// holdUntil keeps the poll off the bar while a seek is in flight.
	holdUntil time.Time
}

// videoSeekHold is how long a seek may take before the poll drives the bar again.
const videoSeekHold = 600 * time.Millisecond

func (p *nativeVideoPreview) Native() ui.NativeWebView { return nil }
func (p *nativeVideoPreview) IsDestroyed() bool        { return p.destroyed }
func (p *nativeVideoPreview) LoadHTML(string)          {}
func (p *nativeVideoPreview) LoadFile(path string) error {
	player, err := video.Open(path)
	if err != nil {
		return err
	}
	p.player = player
	p.ended, p.paused = false, false
	return nil
}
func (p *nativeVideoPreview) Reset() {
	p.generation++
	p.watchGeneration++
	p.ended, p.paused = false, true
	p.holdUntil = time.Time{}
	if p.position != nil {
		p.position.Set(0)
	}
	if p.timer != nil {
		p.timer.Stop()
		p.timer = nil
	}
	if p.player != nil {
		p.player.Close()
		p.player = nil
	}
}
func (p *nativeVideoPreview) Destroy() { p.Reset(); p.destroyed = true }

func (p *nativeVideoPreview) pause() {
	p.paused = true
	p.watchGeneration++
	if p.timer != nil {
		p.timer.Stop()
		p.timer = nil
	}
	if p.player != nil {
		p.player.Pause()
	}
}

func (a *desktop) nativeVideoFor(file *workspaceFile) *nativeVideoPreview {
	t := a.current()
	if t == nil {
		return nil
	}
	return a.nativeVideoForWorkspace(editorScopeForTab(t), file)
}

func (a *desktop) nativeVideoForWorkspace(scope editorScope, file *workspaceFile) *nativeVideoPreview {
	p, _ := a.workspacePreview.mountedFor(workspaceFilePreviewKeyFor(scope, file)).(*nativeVideoPreview)
	return p
}

// Engine events are consumed by MyGo when Video is built. Polling also updates
// the controls, detects playback completion and surfaces asynchronous errors.
func (a *desktop) watchWorkspaceVideo(p *nativeVideoPreview, file *workspaceFile, key string) {
	if p == nil || p.paused || p.player == nil {
		return
	}
	p.watchGeneration++
	watchGeneration := p.watchGeneration
	generation := p.generation
	var tick func()
	tick = func() {
		if p.paused || p.watchGeneration != watchGeneration || p.player == nil {
			return
		}
		p.timer = time.AfterFunc(250*time.Millisecond, func() {
			a.win.Update(func() {
				if p.watchGeneration != watchGeneration {
					return
				}
				p.timer = nil
				if p.destroyed || p.paused || p.generation != generation || p.player == nil || a.workspacePreview.mountedFor(key) != p {
					return
				}
				player := p.player
				if err := player.Err(); err != nil {
					file.PreviewError = err.Error()
					workspace, _, _ := strings.Cut(key, "\x00")
					state := a.mediaForWorkspace(workspace)
					state.stopPlayback()
					a.workspacePreview.releaseVideo(key)
					if group := a.editorGroupContaining(editorScopeForKey(workspace), file.Path); group >= 0 {
						a.touchUI(editorGroupRegion(editorScopeForKey(workspace), group))
					}
					return
				}
				if p.position != nil && !time.Now().Before(p.holdUntil) {
					p.position.Set(player.Position().Seconds())
				}
				if player.Ended() {
					if p.ended {
						p.paused = true
						p.watchGeneration++
						p.timer = nil
						return
					}
					p.ended = true
					if a.workspaceMediaPreviewVisible(file) && a.stepWorkspaceMedia(file, 1, true) {
						if p.generation == generation && p.player == player && !p.ended {
							tick()
						} else {
							p.timer = nil
						}
						return
					}
					workspace, _, _ := strings.Cut(key, "\x00")
					state := a.mediaForWorkspace(workspace)
					state.stopPlayback()
					p.paused = true
					p.watchGeneration++
					p.timer = nil
					return
				}
				tick()
			})
		})
	}
	tick()
}

func videoTime(d time.Duration) string {
	seconds := max(int64(d/time.Second), 0)
	if seconds >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", seconds/3600, seconds/60%60, seconds%60)
	}
	return fmt.Sprintf("%d:%02d", seconds/60, seconds%60)
}

func (a *desktop) workspaceVideoView(file *workspaceFile, p *nativeVideoPreview) {
	player := p.player
	if player == nil {
		return
	}
	if p.position == nil {
		// The initial value is a one-time read on purpose: the poll below keeps it
		// current from here on.
		p.position = ui.NewSignal(ui.Untrack(player.Position).Seconds())
	}
	if p.muted == nil {
		p.muted = ui.NewSignal(player.Muted())
	}
	ui.Column().Key("native-video").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Background(s.RGB(27, 27, 27))).Children(func() {
		ui.Box().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
			ui.Video(player).Fit(ui.Contain).Key("video-frame").Style(s.Width(s.Fill), s.Height(s.Fill))
		})
		ui.Row().Style(s.Width(s.Fill), s.Padding(8), s.Gap(8)).Children(func() {
			flat(locales.Text("后退 10 秒")).OnClick(func() { player.Seek(max(player.Position()-10*time.Second, 0)) })
			flat(locales.Text("前进 10 秒")).OnClick(func() { player.Seek(min(player.Position()+10*time.Second, player.Duration())) })
			// The clock and the bar follow the player's position, not the value it
			// had when the view was made.
			ui.Text(func() string {
				return videoTime(time.Duration(p.position.Get() * float64(time.Second)))
			}).Style(s.FontSize(fsSmall), s.TextColor(s.RGB(220, 220, 220)), s.NoWrap(true))
			ui.DynamicOn(player.Duration, func(duration time.Duration) {
				ui.Slider(p.position, 0, max(duration.Seconds(), 0.001)).Key("video-position").Style(s.Grow(1)).Style(s.MinWidth(40)).Disabled(duration <= 0).
					OnChange(func() {
						p.holdUntil = time.Now().Add(videoSeekHold)
						player.Seek(time.Duration(p.position.Peek() * float64(time.Second)))
					})
				ui.Text(videoTime(duration)).Style(s.FontSize(fsSmall), s.TextColor(s.RGB(220, 220, 220)), s.NoWrap(true))
			})
			ui.DynamicOn(p.muted.Get, func(muted bool) {
				label := locales.Text("静音")
				if muted {
					label = locales.Text("取消静音")
				}
				flat(label).OnClick(func() {
					next := !p.muted.Peek()
					p.muted.Set(next)
					player.SetMuted(next)
				})
			})
			volume := player.Volume()
			uikit.Slider(&volume, 0, 1).Key("video-volume").Style(s.Width(80)).OnChange(func() {
				player.SetVolume(volume)
			})
		})
	})
}
