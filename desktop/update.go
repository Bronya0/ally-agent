package desktop

import (
	"ally-dev/locales"
	"strings"
	"time"

	backend "ally-dev/internal/app"
	"github.com/egoist/mygo"
)

const updateCheckInterval = 6 * time.Hour

func updateApplyLabel(goos string) string {
	if goos == "windows" {
		return locales.Text("安装更新并退出")
	}
	return locales.Text("立即重启更新")
}

func updateReadyNote(goos string) string {
	if goos == "windows" {
		return locales.Text("安装前保存会话、草稿与设置。安装后退出，请重新打开 Ally。")
	}
	return locales.Text("安装前保存会话、草稿与设置，完成后自动重新打开 Ally。")
}

func (u updateStatus) installing() bool {
	return u.State == "preparing" || u.State == "applying" || u.State == "restarting"
}

func (a *desktop) stopUpdateChecks() {
	if a.upd.Timer != nil {
		a.upd.Timer.Stop()
		a.upd.Timer = nil
	}
}

func (a *desktop) installedRelease() bool {
	return packagedReleaseVersion(mygo.App.Version(), a.upd.ReleaseVer)
}

func packagedReleaseVersion(current, bundled string) bool {
	return stableReleasePattern.MatchString(bundled) &&
		strings.TrimPrefix(bundled, "v") == strings.TrimPrefix(current, "v")
}

func (a *desktop) scheduleUpdateCheck(delay time.Duration) {
	a.stopUpdateChecks()
	// Local builds deliberately have no bundled release tag: never offer the
	// old main release as an "upgrade" from a development MyGo binary.
	if !a.ready || a.closing || !a.installedRelease() {
		return
	}
	// This one-shot timer stays armed while the main window is hidden; only a
	// real process shutdown stops it.
	a.upd.Timer = time.AfterFunc(delay, func() {
		a.win.Update(func() {
			if a.closing {
				return
			}
			a.checkUpdates(true)
			a.scheduleUpdateCheck(updateCheckInterval)
		})
	})
}

// Reopening a hidden operation must not start a second worker. In particular,
// once the files were replaced, only the save/quit retry may run.
func (a *desktop) handleActiveUpdate(s updateStatus, silent bool) bool {
	if !s.Busy && !s.Applied && !s.CheckBusy {
		return false
	}
	if !silent && (s.Busy || s.Applied || s.State == "checking") {
		a.upd.Open.Set(true)
	}
	return true
}

func (a *desktop) startUpdate() {
	s := a.upd.status.peek()
	// "Later" keeps the staged archive. Downloading again would delete it.
	if !a.closing && (s.State == "ready" || s.State == "error" && s.RetryApply) {
		a.upd.Open.Set(true)
		return
	}
	a.downloadUpdate(false)
}

func (a *desktop) downloadUpdate(silent bool) {
	state := a.upd.status.peek()
	if a.closing || a.handleActiveUpdate(state, silent) || a.core == nil || a.win == nil {
		return
	}
	tag := state.Tag
	if tag == "" {
		a.checkUpdates(false)
		return
	}
	if !state.CanAuto {
		a.upd.status.change(func(u *updateStatus) { u.State = "available" })
		a.upd.Open.Set(true)
		return
	}
	a.upd.status.change(func(u *updateStatus) {
		u.State, u.Error = "downloading", ""
		u.Progress, u.BytesNow, u.BytesTotal = 0, 0, 0
		u.Busy, u.Silent, u.Cancelling, u.RetryApply = true, silent, false, false
	})
	a.upd.Open.Set(!silent)
	backend.GoSafe("update download", func() {
		result := a.core.DownloadUpdate(tag)
		a.win.Update(func() { a.finishUpdateDownload(result) })
	}, func() {
		a.win.Update(func() {
			a.upd.status.change(func(u *updateStatus) {
				u.Busy = false
				if u.State == "downloading" {
					u.State = "idle"
				}
			})
		})
	})
}

func (a *desktop) finishUpdateDownload(result backend.UpdateDownloadResult) {
	if a.upd.status.peek().Cancelling || result.Error == "cancelled" {
		a.upd.status.change(func(u *updateStatus) { u.State, u.Cancelling, u.Busy = "idle", false, false })
		a.upd.Open.Set(false)
		return
	}
	if !result.OK {
		a.updateFailed(result.Error)
		return
	}
	a.upd.status.change(func(u *updateStatus) { u.State, u.Progress, u.Busy = "ready", 100, false })
	a.upd.Open.Set(true)
}

func (a *desktop) updateFailed(message string) {
	a.upd.status.change(func(u *updateStatus) {
		u.Busy, u.State, u.Error = false, "error", message
		if u.Silent {
			u.SettingsNote = locales.Text("更新失败：") + message
		}
	})
	u := a.upd.status.peek()
	if !u.Silent || u.Applied {
		a.upd.Open.Set(true)
	}
}

func (a *desktop) applyUpdate() {
	state := a.upd.status.peek()
	if a.core == nil || a.win == nil || a.closing || state.Busy || state.CheckBusy || !state.CanAuto || (state.State != "ready" && !state.Applied && !state.RetryApply) {
		return
	}
	if a.modelSaving.Peek() || a.mcpF.Busy.Peek() || a.sshF.Busy.Peek() {
		a.notify(locales.Text("配置正在保存，请稍后更新"))
		return
	}
	for _, t := range a.tabs {
		if t.AttachmentLoading || len(t.PendingAttachments) > 0 {
			a.notify(locales.Text("请先发送或移除待发送附件，再安装更新"))
			return
		}
	}
	a.upd.status.change(func(u *updateStatus) { u.Busy, u.Silent, u.State, u.RetryApply = true, false, "preparing", true })
	a.upd.Open.Set(true)
	proceed := func() {
		a.flushWindowWrites(func(err error) {
			if err != nil {
				a.updateFailed(err.Error())
				return
			}
			if a.upd.status.peek().Applied {
				a.quitAfterUpdate()
				return
			}
			tag := a.upd.status.peek().Tag // captured on the UI thread, never read by a worker
			a.upd.status.change(func(u *updateStatus) { u.State = "applying" })
			backend.GoSafe("update apply", func() {
				result := a.core.ApplyUpdate(tag)
				a.win.Update(func() {
					if !result.OK {
						a.upd.status.change(func(u *updateStatus) { u.RetryApply = false })
						a.updateFailed(result.Error)
						return
					}
					a.upd.status.change(func(u *updateStatus) { u.Applied = true })
					// Stopping runs can enqueue final messages and session writes.
					a.flushWindowWrites(func(err error) {
						if err != nil {
							a.updateFailed(err.Error())
							return
						}
						a.quitAfterUpdate()
					})
				})
			}, func() {
				a.win.Update(func() {
					a.upd.status.change(func(u *updateStatus) { u.State, u.Busy = "ready", false })
				})
			})
		})
	}
	a.prepareUpdateClose(proceed)
}

func (a *desktop) prepareUpdateClose(proceed func()) {
	// A failed restart leaves the editor usable. Applied skips replacing the
	// binary, never the check for unsaved edits made since the last attempt.
	a.prepareWindowClose(proceed, func() {
		a.upd.status.change(func(u *updateStatus) {
			u.Busy, u.State = false, "ready"
			if u.Applied {
				u.State = "error"
			}
		})
	})
}

func (a *desktop) quitAfterUpdate() {
	a.upd.status.change(func(u *updateStatus) { u.State = "restarting" })
	if err := a.core.QuitForUpdate(); err != nil {
		a.updateFailed(err.Error())
	}
}

func (a *desktop) skipUpdate() {
	state := a.upd.status.peek()
	if state.Busy || state.CheckBusy || state.Applied || a.core == nil || a.win == nil {
		return
	}
	tag := state.Tag
	a.upd.status.change(func(u *updateStatus) { u.Busy, u.Silent = true, false })
	backend.GoSafe("update skip", func() {
		result := a.core.SkipUpdate(tag)
		a.win.Update(func() {
			if !result.OK {
				a.updateFailed(result.Error)
				return
			}
			a.prefs.DismissedUpdateTag = tag
			a.savePrefs()
			a.upd.status.change(func(u *updateStatus) { u.State, u.Busy = "available", false })
			a.upd.Open.Set(false)
		})
	}, func() {
		a.win.Update(func() { a.upd.status.change(func(u *updateStatus) { u.Busy = false }) })
	})
}

func (a *desktop) checkUpdates(silent bool) {
	state := a.upd.status.peek()
	if a.closing || a.handleActiveUpdate(state, silent) || a.core == nil || a.win == nil {
		return
	}
	if !a.installedRelease() {
		a.upd.status.change(func(u *updateStatus) { u.SettingsNote = locales.Text("开发构建请手动安装正式发行版") })
		return
	}
	a.upd.status.change(func(u *updateStatus) {
		u.CheckBusy = true
		if !silent {
			u.State = "checking"
			u.SettingsNote = locales.Text("正在检查…")
		}
	})
	if !silent {
		a.upd.Open.Set(true)
	}
	backend.GoSafe("update check", func() {
		result := a.core.CheckForUpdates()
		a.win.Update(func() {
			a.upd.status.change(func(u *updateStatus) { u.CheckBusy = false })
			if a.closing {
				return
			}
			if a.acceptUpdateCheck(result, mygo.App.Version(), silent) {
				a.downloadUpdate(silent)
			}
		})
	}, func() {
		a.win.Update(func() { a.upd.status.change(func(u *updateStatus) { u.CheckBusy = false }) })
	})
}

// A single decision path for startup, periodic checks and the manual button.
func (a *desktop) acceptUpdateCheck(result backend.CheckForUpdatesResult, current string, silent bool) bool {
	if !result.OK {
		a.upd.status.change(func(u *updateStatus) {
			u.SettingsNote = locales.Text("检查更新失败：") + result.Error
			if !silent {
				u.Silent, u.Busy, u.State, u.Error = false, false, "error", result.Error
			}
		})
		if !silent {
			a.upd.Open.Set(true)
		}
		return false
	}
	if !newerStableRelease(result.Tag, current) {
		a.upd.status.change(func(u *updateStatus) {
			u.Tag, u.State = "", "latest"
			u.SettingsNote = locales.Text("已是最新版本")
		})
		return false
	}
	skipped := result.Skipped || a.prefs.DismissedUpdateTag == result.Tag
	staged := !skipped && result.CanAutoUpdate && result.StagedVersion == result.Tag
	a.upd.status.change(func(u *updateStatus) {
		if u.Tag != result.Tag {
			u.RetryApply = false
		}
		u.Tag, u.CanAuto, u.State, u.Error = result.Tag, result.CanAutoUpdate, "available", ""
		u.SettingsNote = locales.Text("发现新版本 ") + result.Tag
		if staged {
			u.State = "ready"
		}
	})
	if !silent || staged {
		a.upd.Open.Set(true)
	}
	return !skipped && !staged && result.CanAutoUpdate && result.AutoUpdateEnabled
}
