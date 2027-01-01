// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"strings"
)

// changePage switches the main area and lazily loads the data that page shows.
// Loading happens in a goroutine and publishes through Window.Update so the
// view never touches the backend.
func (a *desktop) changePage(page string) {
	defer a.publishRoute()
	if !a.ready {
		return
	}
	a.beginSessionNavigation()
	if page != "chat" {
		if a.page == "chat" {
			// Leaving a search forgets the tree owner. A different workspace
			// can be selected before this one is shown again.
			if a.filesF.Search.Query != "" {
				a.dropWorkspaceOfficePreviews(editorScopeForTab(a.current()))
			}
			a.resetFileExplorer()
		}
		a.hideFilePreview()
	}
	if a.page == "settings" && page != "settings" {
		a.commitSettingsOnLeave()
	}
	if a.page == "models" && page != "models" {
		a.cancelVoiceRecording()
		a.cancelOAuthWhenLeaving()
	}
	a.page = page
	a.pageEpoch++
	if page == "settings" {
		a.beginSettings()
	}
	if page == "settings" && voiceInputSupported() && !a.voiceInputDevicesScanned {
		// The scan is a COM enumeration, so it waits until someone opens the page that
		// shows the device list instead of running on every start.
		a.refreshVoiceInputDevices()
	}
	if page == "chat" {
		a.activateTab(a.active)
	}
	switch page {
	case "plugins":
		a.refreshPlugins()
		return
	case "models", "chat":
		if page == "models" && a.activeModelTab() == modelTabChat && a.modelDraft.AuthType == "chatgpt_oauth" && a.oauth != nil {
			a.loadOAuthAccounts()
		}
		if page == "models" && a.imageModels != nil && !a.imageModels.busy.Peek() && !a.imageModels.formOpen.Peek() && a.imageModels.test.Peek() == nil {
			a.imageModels = nil
		}
		return
	}
	if strings.HasPrefix(page, "plugin:") {
		return
	}
	epoch := a.pageEpoch
	a.win.Update(func() {
		if a.pageEpoch != epoch {
			return
		}
		a.refreshPage(page)
	})
}

// refreshPage reloads the current page's data. It is called from the update
// callback, never from the view.
func (a *desktop) refreshPage(page string) {
	switch page {
	case "settings":
		a.loadSettings()
		if a.settings.Tab == "API" {
			a.loadAPIService()
		} else if a.settings.Tab == "Web 端" {
			a.updateWeb(nil)
		}
	case "mcp":
		a.refreshMCPAll()
	case "skills":
		a.loadSkills()
	case "ssh":
		a.refreshSSH()
	case "tasks":
		a.loadTaskCenter()
	case "stats":
		a.loadStats()
	}
}

// configWriteSlot reserves a place in the queue every config write joins: the
// settings pages, the thinking level, the tool toggles and a model save. It
// returns the write this one must wait for and the signal the next writer waits
// on, so two of them never interleave and a later one cannot overwrite what an
// earlier one just saved. Close done once the write and its publish are through.
func (a *desktop) configWriteSlot() (chan struct{}, chan struct{}) {
	previous := a.configSaveTail
	done := make(chan struct{})
	a.configSaveTail = done
	return previous, done
}

// waitConfigWrite holds a background writer until the write before it landed.
func waitConfigWrite(previous chan struct{}) {
	if previous != nil {
		<-previous
	}
}

// A saved session loads off the UI thread. Later navigation takes ownership of
// the visible page, even if it selects the tab that was already active.
func (a *desktop) beginSessionNavigation() uint64 {
	a.sessionNavigationSequence++
	a.pendingSessionOpenID = ""
	return a.sessionNavigationSequence
}

func (a *desktop) ownsSessionNavigation(sequence uint64) bool {
	return !a.closing && !a.quitReady && a.sessionNavigationSequence == sequence
}
