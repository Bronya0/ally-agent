// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/google/uuid"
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
	if err := a.ensureInitialized(); err != nil {
		return err
	}
	req.Base, req.Draft = cloneConfig(req.Base), cloneConfig(req.Draft)
	var name, dest string
	var imageData []byte
	if path := req.BackgroundPath; path != nil && *path != "" {
		data, ext, err := readBackgroundImageFromFile(*path)
		if err != nil {
			return err
		}
		name = "background." + uuid.NewString() + "." + ext
		dest = filepath.Join(appDataDir(), name)
		imageData = data
	}
	committed := false
	defer func() {
		if !committed && dest != "" {
			_ = os.Remove(dest)
		}
	}()
	if err := a.saveSettingsConfig(func(current *ConfigState) error {
		cfg := applyOwnedSettingsChanges(*current, req.Base, req.Draft)
		if req.BackgroundPath != nil {
			cfg.BackgroundImage = name
		}
		if dest != "" {
			if err := writeAtomicBytes(dest, imageData, 0600); err != nil {
				return err
			}
		}
		*current = cfg
		return nil
	}); err != nil {
		return err
	}
	committed = true
	if req.BackgroundPath != nil {
		a.configWriteMu.Lock()
		a.mu.Lock()
		keep := a.config.BackgroundImage
		a.mu.Unlock()
		purgeStaleBackgroundFiles(appDataDir(), keep)
		a.configWriteMu.Unlock()
	}
	return nil
}
