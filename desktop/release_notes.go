// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"ally-dev/locales"
	"ally-dev/resources"
	"encoding/json"
	"log"
	"regexp"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

var releaseNotesVersion = regexp.MustCompile(`^v?\d+\.\d+\.\d+$`)

type bundledReleaseNotes struct {
	Version string `json:"version"`
	Body    string `json:"body"`
}

func (a *desktop) loadReleaseNotes() {
	data, err := resources.Assets.ReadFile("release_notes.json")
	var notes bundledReleaseNotes
	if err == nil {
		err = json.Unmarshal(data, &notes)
	}
	if err != nil {
		log.Printf("read bundled release notes: %v", err)
		return
	}
	a.upd.ReleaseVer = strings.TrimSpace(notes.Version)
	a.upd.ReleaseBody = strings.TrimSpace(notes.Body)
}

func shouldShowReleaseNotes(version, body, seen string) bool {
	version = strings.TrimSpace(version)
	return releaseNotesVersion.MatchString(version) && strings.TrimSpace(body) != "" && version != strings.TrimSpace(seen)
}

// Called after startup completes, never while building a view.
func (a *desktop) maybeShowReleaseNotes() {
	defer a.touchUI("release-notes")
	a.upd.ReleaseOpen = a.ready && shouldShowReleaseNotes(a.upd.ReleaseVer, a.upd.ReleaseBody, a.prefs.SeenReleaseNotes)
}

func (a *desktop) closeReleaseNotes() {
	a.setSurface(&a.upd.ReleaseOpen, false)
	a.touchUI("release-notes")
	if a.upd.ReleaseVer != "" && a.prefs.SeenReleaseNotes != a.upd.ReleaseVer {
		a.prefs.SeenReleaseNotes = a.upd.ReleaseVer
		a.savePrefs()
	}
}

func (a *desktop) releaseNotesMarkdown(options **markdown.Options, scope string) {
	if *options == nil {
		*options = a.readingMarkdownOptions(scope)
	}
	a.configureReadingMarkdown(*options)

	markdown.View(a.upd.ReleaseBody, *options).Key(scope).Style(s.Width(s.Fill)).Style(s.MinWidth(0))
}

func (a *desktop) releaseNotesDialog() {
	c := ui.Current()
	if !a.upd.ReleaseOpen {
		return
	}

	_, h := c.Size().Get().Width, c.Size().Get().Height

	ui.DialogBase(a.surfaceSignal(&a.upd.ReleaseOpen, a.closeReleaseNotes), func(backdrop, panel ui.Element) {
		modalBackdrop(backdrop)
		modalPanelChrome(panel, widthModalWide)
		ui.Column().Style(s.Width(s.Fill), s.Gap(gapSection)).Selectable().Children(func() {
			modalTitle(locales.Text("本次更新"), locales.Text("版本 ")+a.upd.ReleaseVer+locales.Text(" · 新版本首次启动时显示一次"))

			ui.ScrollView().Key("release-notes-scroll").Style(s.Width(s.Fill), s.MinHeight(0), s.MaxHeight(min(560, h*0.62))).Label(locales.Text("版本亮点正文")).Children(func() {
				a.releaseNotesMarkdown(&a.upd.ReleaseDialogMD, "release-notes-dialog-markdown")
			})
			modalActions(func() {
				primary(locales.Text("关闭")).OnClick(a.closeReleaseNotes)
			})
		})
	})
}
