// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	backend "ally-dev/internal/app"
	"ally-dev/locales"
	"errors"
	"reflect"
)

type settingsConfigHost interface {
	SaveNativeSettings(backend.NativeSettingsRequest) error
	GetConfig() (backend.ConfigState, error)
	SetAutostartEnabled(bool) error
}

type settingsCommit struct {
	request        backend.NativeSettingsRequest
	configChanged  bool
	autostart      *bool
	autostartValue bool
	sequence       uint64
}

type settingsSaveResult struct {
	config                  *backend.ConfigState
	configErr, autostartErr error
	prefsErr                error
}

func (r settingsSaveResult) err() error { return errors.Join(r.configErr, r.autostartErr, r.prefsErr) }

func (a *desktop) settingsBaseline() backend.ConfigState {
	if a.settingsBase != nil {
		return *a.settingsBase
	}
	return normalizeSettingsConfig(a.config)
}

func (a *desktop) settingsConfigPending() bool {
	baseline := a.settingsBaseline()
	backgroundPending := a.settings.BackgroundPath != nil
	if submitted := a.settingsInFlight; submitted != nil {
		baseline = submitted.request.Draft
		backgroundPending = !reflect.DeepEqual(a.settings.BackgroundPath, submitted.request.BackgroundPath)
	}
	return backgroundPending || !reflect.DeepEqual(normalizeSettingsConfig(a.settingsConfigDraft()), baseline)
}

func (a *desktop) settingsPendingEdits() bool {
	autostart := a.autostartValue
	if submitted := a.settingsInFlight; submitted != nil {
		autostart = submitted.autostartValue
	}
	return a.prefsPending || a.settings.Autostart != autostart || a.settingsConfigPending()
}

// Take one final snapshot on the main thread; typing and changing controls do
// not perform I/O. This plan is shared by page leave and the quit/update barrier.
func (a *desktop) prepareSettingsCommit() settingsCommit {
	plan := settingsCommit{autostartValue: a.settings.Autostart}
	plan.request.Base = a.settingsBaseline().Clone()
	plan.request.Draft = normalizeSettingsConfig(a.settingsConfigDraft()).Clone()
	if submitted := a.settingsInFlight; submitted != nil {
		plan.request.Base = settingsRevertBaseline(plan.request.Base, submitted.request, plan.request.Draft)
	}
	plan.configChanged = a.settings.BackgroundPath != nil || !reflect.DeepEqual(plan.request.Base, plan.request.Draft)
	if path := a.settings.BackgroundPath; path != nil {
		copy := *path
		plan.request.BackgroundPath = &copy
	}
	pending := a.settingsInFlight
	autostartPending := pending != nil && (pending.autostart != nil || a.settings.Autostart != pending.autostartValue)
	if a.settings.Autostart != a.autostartValue || autostartPending {
		plan.autostart = boolPtr(a.settings.Autostart)
	}
	a.configDraft = plan.request.Draft.Clone()
	return plan
}

// A user can return while an earlier save is queued and revert a value to its
// original state. Include that revert in the next transaction, while keeping
// other pending edits eligible for retry if the earlier transaction failed.
// Carry both ends of the pending change: its draft can already be a revert
// that has not reached disk yet.
func settingsRevertBaseline(base backend.ConfigState, submitted backend.NativeSettingsRequest, draft backend.ConfigState) backend.ConfigState {
	previous := [2]reflect.Value{reflect.ValueOf(submitted.Draft), reflect.ValueOf(submitted.Base)}
	desired := reflect.ValueOf(draft)
	dest := reflect.ValueOf(&base).Elem()
	for i := 0; i < dest.NumField(); i++ {
		field := dest.Field(i)
		if !field.CanSet() || !reflect.DeepEqual(field.Interface(), desired.Field(i).Interface()) {
			continue
		}
		for _, prior := range previous {
			if !reflect.DeepEqual(prior.Field(i).Interface(), desired.Field(i).Interface()) {
				field.Set(prior.Field(i))
				break
			}
		}
	}
	return base
}

func (plan settingsCommit) persist(host settingsConfigHost) settingsSaveResult {
	var result settingsSaveResult
	if plan.configChanged {
		result.configErr = host.SaveNativeSettings(plan.request)
		if result.configErr != nil {
			return result
		}
		cfg, err := host.GetConfig()
		result.configErr = err
		if err == nil {
			result.config = &cfg
		}
	}
	if plan.autostart != nil {
		result.autostartErr = host.SetAutostartEnabled(*plan.autostart)
	}
	return result
}

func (a *desktop) saveSettings(notice ...string) {
	plan := a.prepareSettingsCommit()
	if a.core == nil || a.win == nil {
		return
	}
	var prefsResult <-chan error
	if a.prefsPending {
		a.committingSettings = true
		prefsResult = a.savePrefs()
		a.committingSettings = false
	}
	if !plan.configChanged && plan.autostart == nil && prefsResult == nil {
		return
	}
	a.settingsSaveSequence++
	plan.sequence = a.settingsSaveSequence
	a.settingsInFlight = &plan
	previous, done := a.configWriteSlot()
	go func() {
		defer close(done)
		waitConfigWrite(previous)
		result := plan.persist(a.core)
		if plan.configChanged {
			a.writeFailures.record("config", result.configErr)
		}
		if plan.autostart != nil && result.configErr == nil {
			a.writeFailures.record("autostart", result.autostartErr)
		}
		if prefsResult != nil {
			result.prefsErr = <-prefsResult
		}
		a.updateRegions([]string{"settings"}, func() {
			a.applySettingsSave(plan, result)
			if err := result.err(); err != nil {
				a.notifyError(locales.Text("保存设置失败：") + err.Error())
				return
			}
			if len(notice) > 0 {
				a.notifySuccess(notice[0])
			}
		})
	}()
}

func (a *desktop) applySettingsSave(plan settingsCommit, result settingsSaveResult) {
	if result.config != nil {
		toolsChanged := !reflect.DeepEqual(a.config.DisabledTools, result.config.DisabledTools)
		proxyChanged := a.config.ProxyMode != result.config.ProxyMode
		a.config = *result.config
		a.syncChatBackground()
		if proxyChanged {
			a.refreshNativeTray()
		}
		if toolsChanged {
			a.refreshMCPInventory()
		}
	}
	if result.configErr == nil && result.autostartErr == nil && plan.autostart != nil {
		a.autostartValue = *plan.autostart
	}
	latest := plan.sequence == a.settingsSaveSequence
	if latest {
		a.settingsInFlight = nil
		if result.prefsErr != nil {
			a.prefsPending = true
		}
	}
	// Writes complete in order. Even while a newer edit is queued, a successful
	// write becomes the retry baseline if that newer edit fails. Only the latest
	// completion may change the live form.
	if result.configErr == nil && (latest || a.settingsInFlight != nil && result.config != nil) {
		baseline := plan.request.Draft
		// A queued tray action may have changed the proxy while this form
		// saved other fields. Rebase the mode and preserve any newer edit.
		if latest && a.configDraft.ProxyMode == baseline.ProxyMode {
			a.setProxyModeDraft(a.config.ProxyMode)
		}
		baseline.ProxyMode = a.config.ProxyMode
		if path := plan.request.BackgroundPath; path != nil && result.config != nil {
			baseline.BackgroundImage = result.config.BackgroundImage
			if current := a.settings.BackgroundPath; latest && current != nil && *current == *path {
				a.settings.BackgroundPath = nil
				a.configDraft.BackgroundImage = baseline.BackgroundImage
			}
		}
		a.settingsBase = &baseline
	}
}

func (a *desktop) commitSettingsOnLeave() {
	a.settingsLoadSequence++
	if a.voiceHotkeyCapturing {
		a.finishVoiceHotkeyCapture("")
	}
	if a.settingsPendingEdits() {
		a.saveSettings(locales.Text("设置已保存"))
	}
}

func (a *desktop) beginSettings() {
	a.contextToolsOpen = false
	a.contextSubagentToolsOpen = false
	a.settings.ContextLoadingConfirmOpen.Set(false)
	a.settings.ContextLoadingToDisable = ""
	a.settingsLoadSequence++
	if a.settingsInFlight == nil && (a.settingsBase == nil || !a.settingsPendingEdits()) {
		a.configDraft = a.config
		a.syncSettingsForm()
	}
}

// Wait for queued commits and reject stale page loads. A late result updates
// persisted state without replacing anything the user has begun editing.
func (a *desktop) loadSettings() {
	a.settingsLoadSequence++
	sequence := a.settingsLoadSequence
	previous := a.configSaveTail
	go func() {
		waitConfigWrite(previous)
		cfg, err := a.core.GetConfig()
		if err != nil {
			a.updateRegions([]string{"settings"}, func() { a.notifyError(err.Error()) })
			return
		}
		autostart, _ := a.core.GetAutostartEnabled()
		a.updateRegions([]string{"settings"}, func() {
			if !a.applySettingsLoad(sequence, previous, cfg, autostart) {
				return
			}
			a.refreshMCPInventory()
		})
	}()
}

func (a *desktop) applySettingsLoad(sequence uint64, previous chan struct{}, cfg backend.ConfigState, autostart bool) bool {
	if sequence != a.settingsLoadSequence || a.page != "settings" || a.closing || previous != a.configSaveTail {
		return false
	}
	pending := a.settingsPendingEdits() || a.settingsInFlight != nil
	autostartEdited := a.settings.Autostart != a.autostartValue || a.settingsInFlight != nil
	a.config = cfg
	a.syncChatBackground()
	a.autostartValue = autostart
	if !autostartEdited {
		a.settings.Autostart = autostart
	}
	if !pending {
		a.configDraft = cfg
		a.syncSettingsForm()
	}
	return true
}
