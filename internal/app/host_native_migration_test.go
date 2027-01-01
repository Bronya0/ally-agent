// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNativeDataUpgradeDetectionAndPreparation(t *testing.T) {
	root := t.TempDir()
	t.Setenv("ALLY_DATA_DIR", root)
	a := NewApp()
	if a.NativeDataUpgradePending() {
		t.Fatal("fresh installation shows upgrade")
	}
	if err := os.WriteFile(filepath.Join(root, "native-ui.json"), []byte(`{"appearance":"dark"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if !a.NativeDataUpgradePending() {
		t.Fatal("legacy data not detected")
	}
	if err := a.LockNativeDataDirectory(); err != nil {
		t.Fatal(err)
	}
	if a.globalDB != nil {
		t.Fatal("lock blocked on migration")
	}
	if err := a.PrepareNativeDataUpgrade(t.Context()); err != nil {
		t.Fatal(err)
	}
	if a.NativeDataUpgradePending() {
		t.Fatal("upgrade repeated")
	}
	if a.sessionDB == nil || a.globalDB == nil {
		t.Fatal("storage not prepared")
	}
	if err := a.ShutdownNative(); err != nil {
		t.Fatal(err)
	}
}
