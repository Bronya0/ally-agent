//go:build !windows && !darwin

// SPDX-License-Identifier: GPL-3.0-only
package chatgpt

func vaultKey(create bool) (string, error) { return keyringVaultKey(create) }
