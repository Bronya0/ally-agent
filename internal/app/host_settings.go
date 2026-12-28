// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"errors"
	"fmt"
)

var ErrManualProxyNotConfigured = errors.New("manual proxy URL is not configured")

// SetNativeProxyMode changes only the proxy mode using the settings transaction.
func (a *App) SetNativeProxyMode(mode string) error {
	switch mode {
	case proxyModeOff, proxyModeSystem, proxyModeManual:
	default:
		return fmt.Errorf("invalid proxy mode: %q", mode)
	}
	return a.saveSettingsConfig(func(current *ConfigState) error {
		if mode == proxyModeManual && normalizeProxyURL(current.ProxyURL, "http") == "" {
			return ErrManualProxyNotConfigured
		}
		current.ProxyMode = mode
		return nil
	})
}

type NativeSettingsRequest struct {
	Base, Draft ConfigState
	// Nil preserves the background; empty clears it; otherwise a picked file.
	BackgroundPath *string
}

// SaveNativeSettings applies only the native form's edits under the same
// config transaction used by models, skills, tools and ordinary config saves.
func (a *App) SaveNativeSettings(req NativeSettingsRequest) error {
	req.Base, req.Draft = cloneConfig(req.Base), cloneConfig(req.Draft)
	apply := func(current *ConfigState) {
		*current = applyOwnedSettingsChanges(*current, req.Base, req.Draft)
	}
	if req.BackgroundPath != nil {
		_, err := a.saveBackgroundImageFromFile(*req.BackgroundPath, apply)
		return err
	}
	return a.saveSettingsConfig(func(current *ConfigState) error {
		apply(current)
		return nil
	})
}
