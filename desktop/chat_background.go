// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"bytes"
	"image"
	"io"
	"os"
	"path/filepath"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type chatBackgroundView struct {
	name    string
	bitmap  *ui.Bitmap
	opacity float32
}

// Load once per configured image, not while building or painting chat rows.
func loadChatBackground(dir, name string) *ui.Bitmap {
	if name == "" || filepath.Base(name) != name || !strings.HasPrefix(name, "background.") {
		return nil
	}
	const maxBytes = 12 * 1024 * 1024
	f, err := os.Open(filepath.Join(dir, name))
	if err != nil {
		return nil
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil || len(data) > maxBytes {
		return nil
	}
	info, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || info.Width <= 0 || info.Height <= 0 || int64(info.Width)*int64(info.Height) > 64000000 {
		return nil
	}
	bitmap, _ := ui.DecodeBitmapScaled(data, 2048)
	return bitmap
}

func (a *desktop) syncChatBackground() {
	opacity := float32(a.config.BackgroundOpacity)
	name := a.config.BackgroundImage
	if opacity <= 0 {
		name = ""
	}
	current := a.chatBackground.Peek()
	if current.name == name {
		current.opacity = opacity
		a.chatBackground.Set(current)
		return
	}
	a.chatBackground.Set(chatBackgroundView{name: name, opacity: opacity})
	if name == "" || a.core == nil || a.win == nil {
		return
	}
	dir := a.core.AppDataDir()
	go func() {
		bitmap := loadChatBackground(dir, name)
		a.win.Update(func() {
			current := a.chatBackground.Peek()
			if a.closing || current.name != name {
				return
			}
			current.bitmap = bitmap
			a.chatBackground.Set(current)
		})
	}()
}

func (a *desktop) chatBackgroundLayer() {
	ui.Show(func() bool { return a.chatBackground.Get().bitmap != nil }, func() {
		ui.Image(func() ui.ImageSource { return a.chatBackground.Get().bitmap }).Fit(ui.Cover).
			Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Width(s.Percent(100)), s.Height(s.Percent(100)),
				s.Opacity(func() float32 { return a.chatBackground.Get().opacity })).
			PassThrough(true).AccessHidden(true)
	})
}
