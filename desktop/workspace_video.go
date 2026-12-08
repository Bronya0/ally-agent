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
	player     *ui.VideoPlayer
	timer      *time.Timer
	generation uint64
	destroyed  bool
}

func (p *nativeVideoPreview) Native() ui.NativeWebView { return nil }
func (p *nativeVideoPreview) IsDestroyed() bool        { return p.destroyed }
func (p *nativeVideoPreview) LoadHTML(string)          {}
func (p *nativeVideoPreview) LoadFile(path string) error {
	player, err := video.Open(path)
	if err != nil {
		return err
	}
	p.player = player
	return nil
}
func (p *nativeVideoPreview) Reset() {
	p.generation++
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

func (a *desktop) nativeVideoFor(file *workspaceFile) *nativeVideoPreview {
	p, _ := a.workspacePreview.mountedFor(a.workspaceFilePreviewKey(file)).(*nativeVideoPreview)
	return p
}

// Engine events are consumed by MyGo when Video is built. Polling also updates
// the controls, detects playback completion and surfaces asynchronous errors.
func (a *desktop) watchWorkspaceVideo(p *nativeVideoPreview, file *workspaceFile, key string) {
	generation := p.generation
	var tick func()
	tick = func() {
		p.timer = time.AfterFunc(250*time.Millisecond, func() {
			a.win.Update(func() {
				if p.destroyed || p.generation != generation || p.player == nil || a.workspacePreview.mountedFor(key) != p {
					return
				}
				player := p.player
				if err := player.Err(); err != nil {
					file.PreviewError = err.Error()
					workspace, _, _ := strings.Cut(key, "\x00")
					state := a.mediaForWorkspace(workspace)
					state.playing, state.autoplay = false, false
					p.Reset()
					return
				}
				if player.Ended() {
					workspace, _, _ := strings.Cut(key, "\x00")
					state := a.mediaForWorkspace(workspace)
					if a.activeFile() == file && a.page == "chat" && a.explorer && !a.mainWindowHidden && !a.win.IsMinimized() {
						a.stepWorkspaceMedia(file, 1, true)
					} else {
						state.playing, state.autoplay = false, false
					}
					if p.generation != generation || p.player == nil {
						return
					}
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
	ui.Column().Key("native-video").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Background(s.RGB(27, 27, 27))).Children(func() {
		ui.Box().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
			ui.Video(player).Fit(ui.Contain).Key("video-frame").Style(s.Width(s.Fill), s.Height(s.Fill))
		})
		ui.Row().Style(s.Width(s.Fill), s.Padding(8), s.Gap(8)).Children(func() {
			flat(locales.Text("后退 10 秒")).OnClick(func() { player.Seek(max(player.Position()-10*time.Second, 0)) })
			flat(locales.Text("前进 10 秒")).OnClick(func() { player.Seek(min(player.Position()+10*time.Second, player.Duration())) })
			ui.Text(videoTime(player.Position())).Style(s.FontSize(fsSmall), s.TextColor(s.RGB(220, 220, 220)), s.NoWrap(true))
			duration := player.Duration()
			position := player.Position().Seconds()

			slider := uikit.Slider(&position, 0, max(duration.Seconds(), 0.001)).Key("video-position").Style(s.Grow(1)).Style(s.MinWidth(40)).Disabled(duration <= 0)
			slider.OnChange(func() {
				player.Seek(time.Duration(position * float64(time.Second)))
			})
			ui.Text(videoTime(duration)).Style(s.FontSize(fsSmall), s.TextColor(s.RGB(220, 220, 220)), s.NoWrap(true))
			label := locales.Text("静音")
			if player.Muted() {
				label = locales.Text("取消静音")
			}
			flat(label).OnClick(func() { player.SetMuted(!player.Muted()) })
			volume := player.Volume()
			uikit.Slider(&volume, 0, 1).Key("video-volume").Style(s.Width(80)).OnChange(func() {
				player.SetVolume(volume)
			})
		})
	})
}
