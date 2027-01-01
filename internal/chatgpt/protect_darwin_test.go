// SPDX-License-Identifier: GPL-3.0-only
package chatgpt

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zalando/go-keyring"
)

func fakeKeychain(t *testing.T, lookup, create string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "security")
	script := `#!/bin/sh
case "$*" in
"find-generic-password -s io.github.bronya0.ally.chatgpt -wa vault-key-v1")
    ` + lookup + ` ;;
"-i")
    IFS= read -r line || exit 1
    printf '%s' "$line" > "$0.input"
    ` + create + ` ;;
*) exit 2 ;;
esac
`
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestMacVaultKeyExistingFormats(t *testing.T) {
	t.Parallel()
	want := strings.Repeat("A", 43)
	for _, value := range []string{want, "go-keyring-base64:" + base64.StdEncoding.EncodeToString([]byte(want)), "go-keyring-encoded:" + hex.EncodeToString([]byte(want))} {
		path := fakeKeychain(t, "echo "+value, "exit 1")
		if got, err := macVaultKey(t.Context(), path, true); err != nil || got != want {
			t.Fatalf("existing key was not preserved: %v", err)
		}
	}
}

func TestMacVaultKeyCreatesOnlyWhenMissing(t *testing.T) {
	t.Parallel()
	path := fakeKeychain(t, "exit 44", "exit 0")
	if _, err := macVaultKey(t.Context(), path, false); !errors.Is(err, keyring.ErrNotFound) {
		t.Fatalf("read-only lookup: %v", err)
	}
	value, err := macVaultKey(t.Context(), path, true)
	if err != nil || len(value) != 43 {
		t.Fatalf("missing key creation: %v", err)
	}
	data, err := os.ReadFile(path + ".input")
	want := "add-generic-password -s io.github.bronya0.ally.chatgpt -a vault-key-v1 -w go-keyring-base64:" + base64.StdEncoding.EncodeToString([]byte(value))
	if err != nil || string(data) != want {
		t.Fatal("unexpected keychain input, identity or encoding")
	}
	for _, lookup := range []string{"echo 'private keychain could not be found' >&2; exit 1", "echo go-keyring-base64:!"} {
		path = fakeKeychain(t, lookup, "exit 0")
		value, err = macVaultKey(t.Context(), path, true)
		if value != "" || err == nil || strings.Contains(err.Error(), "private") {
			t.Fatal("invalid or unavailable key replaced or diagnostic disclosed")
		}
	}
}

func TestMacVaultKeyBoundsLockedKeychain(t *testing.T) {
	t.Parallel()
	const blocked = "exec /bin/sleep 4"
	for _, lookup := range []string{blocked, "exit 44"} {
		t.Run(lookup, func(t *testing.T) {
			t.Parallel()
			path := fakeKeychain(t, lookup, blocked)
			// macOS may spend a few hundred ms starting a new executable.
			ctx, cancel := context.WithTimeout(t.Context(), 750*time.Millisecond)
			value, err := macVaultKey(ctx, path, true)
			cancel()
			if value != "" || !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("locked keychain must fail closed on deadline: %v", err)
			}
			if _, err := os.Stat(path + ".input"); (err == nil) != (lookup != blocked) {
				t.Fatal("creation should be attempted only after a missing item")
			}
		})
	}
}
