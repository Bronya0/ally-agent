// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"fmt"
	"sync"

	"ally-dev/resources"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var originalRailIcons = func() map[string]*ui.SVG {
	result := map[string]*ui.SVG{}
	// ssh 不在表里：它用 theme.go 里自绘的 sshGlyph，和对话里的 SSH 命令分组
	// 同一个形状。
	for _, name := range []string{"chat", "skills", "mcp", "models", "tasks", "stats", "plugins", "settings", "history", "github", "folderopen"} {
		directory := "antd"
		switch name {
		case "skills", "models", "tasks", "plugins", "folderopen":
			// Keep icon names stable across the rail, headers and action buttons.
			directory = "navigation"
		}
		data, err := resources.Assets.ReadFile("icons/" + directory + "/" + name + ".svg")
		if err == nil {
			if icon, err := ui.ParseSVG(data); err == nil {
				result[name] = icon
			}
		}
	}
	return result
}()

// The support artwork is decoded the first time the settings page needs it, so
// a session that never opens that tab carries no extra bitmap.
var (
	supportOnce                         sync.Once
	githubStarIllustration, wechatPayQR *ui.Bitmap
)

func loadSupportImages() {
	supportOnce.Do(func() {
		githubStarIllustration = decodeEmbeddedBitmap("support/github-star.png")
		wechatPayQR = decodeEmbeddedBitmap("support/wechat-pay.jpg")
	})
}

// decodeEmbeddedBitmap decodes artwork from the embedded assets; a missing or
// broken file just leaves the picture out instead of failing the page.
func decodeEmbeddedBitmap(name string) *ui.Bitmap {
	data, err := resources.Assets.ReadFile(name)
	if err != nil {
		return nil
	}
	image, err := ui.DecodeBitmap(data)
	if err != nil {
		return nil
	}
	return image
}

// Only the selected character is decoded; the compressed embedded artwork
// remains available for a later selection without retaining every bitmap.
func decodeAvatarStyle(style string) map[string]*ui.Bitmap {
	return decodeAvatarPoses(style, avatarAll)
}

// Decode just the selected idle frame before mounting the welcome page. The
// remaining poses load in the background without decoding this frame again.
func (a *desktop) prepareAvatar() {
	style := a.prefs.Avatar
	a.avatarStyle = style
	if style == "custom" {
		a.customAvatar = a.loadCustomAvatar()
		return
	}
	a.avatarPoses = decodeAvatarPoses(style, avatarFirst)
}

type avatarFrames int

const (
	avatarAll avatarFrames = iota
	avatarFirst
	avatarRemaining
)

func decodeAvatarPoses(style string, frames avatarFrames) map[string]*ui.Bitmap {
	result := map[string]*ui.Bitmap{}
	if style == "eye" || style == "custom" {
		return result
	}
	for _, pose := range []string{"idle", "proud", "stretch", "happy", "idle-blink", "pat", "sleeping", "thinking"} {
		if style == "bot" || frames == avatarFirst && pose != "idle" || frames == avatarRemaining && pose == "idle" {
			continue
		}
		if style == "whale" && pose != "idle" && pose != "idle-blink" && pose != "pat" && pose != "sleeping" && pose != "thinking" {
			continue
		}
		if (pose == "idle-blink" || pose == "pat" || pose == "sleeping" || pose == "thinking") && style != "deepseek" && style != "glm" && style != "whale" {
			continue
		}
		path := fmt.Sprintf("avatar/%s/%s.webp", style, pose)
		if style == "whale" && pose == "idle" {
			path = "avatar/whale/delighted-320.webp"
		}
		if style == "whale" && pose == "sleeping" {
			path = "avatar/whale/sleeping-bust.webp"
		}
		data, err := resources.Assets.ReadFile(path)
		if err != nil {
			continue
		}
		bitmap, err := ui.DecodeBitmap(data)
		if err == nil {
			result[pose] = bitmap
		}
	}
	if style == "bot" {
		for n := 0; n < 100 && (frames != avatarFirst || n == 0); n++ {
			if frames == avatarRemaining && n == 0 {
				continue
			}
			data, err := resources.Assets.ReadFile(fmt.Sprintf("avatar/bot/frame%02d.png", n))
			if err == nil {
				if bitmap, err := ui.DecodeBitmap(data); err == nil {
					result[fmt.Sprintf("frame%02d", n)] = bitmap
				}
			}
		}
	}
	return result
}

func (a *desktop) avatarSelection() *ui.Signal[string] {
	if a.avatarChoice == nil {
		a.avatarChoice = ui.NewSignal(a.prefs.Avatar)
	}
	return a.avatarChoice
}

func (a *desktop) selectAvatarStyle(style string) {
	if style != "custom" {
		a.customAvatar = nil
	}
	a.prefs.Avatar = style
	if a.avatarChoice != nil {
		a.avatarChoice.Set(style)
	}
	a.touchUI("settings-pet")
	a.savePrefs()
	a.avatarLoadID++
	id := a.avatarLoadID
	releaseAvatarPoses(a.avatarPoses)
	a.avatarStyle, a.avatarPoses = style, nil
	a.resetAvatarMotion()
	if style == "custom" && a.customAvatar == nil && a.win != nil {
		go func() {
			bitmap := a.loadCustomAvatar()
			a.win.Update(func() {
				if !a.closing && id == a.avatarLoadID {
					a.customAvatar = bitmap
					a.avatarArtReady()
				} else if bitmap != nil {
					bitmap.ReleasePixels()
				}
			})
		}()
		return
	}
	if style == "custom" || style == "eye" || a.win == nil {
		return
	}
	go func() {
		poses := decodeAvatarStyle(style)
		a.win.Update(func() {
			if !a.closing && id == a.avatarLoadID {
				a.avatarPoses = poses
				a.avatarArtReady()
			} else {
				releaseAvatarPoses(poses)
			}
		})
	}()
}

func (a *desktop) avatarArtReady() {
	a.invalidatePet()
	if a.win != nil {
		a.win.Invalidate()
	}
}

var eyeArtwork = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="164" height="164" viewBox="0 0 164 164"><path d="M17 82c14-28 38-43 65-43s51 15 65 43c-14 28-38 43-65 43S31 110 17 82Z" fill="#d9e1fa"/><circle cx="82" cy="82" r="47" fill="#8da5df" stroke="#536a9e" stroke-width="2"/><path d="M82 34 Q71 82 82 130 Q93 82 82 34Z" fill="#252c42"/><path d="M85 50 L78 76 L83 76 L75 114 L91 70 L84 70Z" fill="#e7edff"/><path d="M26 82c13 18 32 28 56 28s43-10 56-28" fill="none" stroke="#8da5df" stroke-width="2"/></svg>`))

// The welcome and pet windows use the same artwork and animation state. Only
// one surface asks for animation frames; the other paints a fixed idle pose.
func (a *desktop) avatarDrawing() ui.Element {
	c := ui.Current()
	return ui.Box().Key("welcome-avatar-art").Style(s.Width(s.Fill), s.Height(s.Fill)).Draw(func(p *ui.Painter, r ui.Rect) {
		// Read at paint: the avatar redraws as the preference changes.
		a.paintAvatar(p, r, ui.Untrack(c.Preferences).ReduceMotion, a.avatarAnimationEnabled(avatarOnWelcome))
	})
}

func init() {
	for _, weight := range []int{400, 500, 600, 700} {
		data, err := resources.Assets.ReadFile(fmt.Sprintf("fonts/Inter-%d.ttf", weight))
		if err == nil {
			_ = ui.RegisterFont(data, interFamily)
		}
	}
}

func releaseAvatarPoses(poses map[string]*ui.Bitmap) {
	for _, bitmap := range poses {
		if bitmap != nil {
			bitmap.ReleasePixels()
		}
	}
}
