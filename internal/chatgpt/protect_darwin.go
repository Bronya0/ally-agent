// SPDX-License-Identifier: GPL-3.0-only
package chatgpt

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/zalando/go-keyring"
)

func vaultKey(create bool) (string, error) {
	// App and desktop tests install an in-memory go-keyring provider.
	if testing.Testing() {
		return keyringVaultKey(create)
	}
	// A locked Keychain can otherwise block run completion indefinitely.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return macVaultKey(ctx, "/usr/bin/security", create)
}

// Match go-keyring's existing on-disk encodings, but bound the entire
// lookup/create transaction and never return output from security in errors.
func macVaultKey(ctx context.Context, path string, create bool) (string, error) {
	const prefix = "go-keyring-base64:"
	get := func() (string, error) {
		cmd := exec.CommandContext(ctx, path, "find-generic-password", "-s", vaultService, "-wa", vaultAccount)
		cmd.WaitDelay = 100 * time.Millisecond
		out, err := cmd.Output()
		if err != nil {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			// errSecItemNotFound (-25300) has exit status 44. Older tools
			// can report a generic failure with the standard diagnostic.
			var exit *exec.ExitError
			if errors.As(err, &exit) && (exit.ExitCode() == 44 || bytes.Contains(exit.Stderr, []byte("specified item could not be found in the keychain"))) {
				return "", keyring.ErrNotFound
			}
			return "", errors.New("keychain lookup failed")
		}
		value := strings.TrimSpace(string(out))
		var raw []byte
		if s, ok := strings.CutPrefix(value, prefix); ok {
			raw, err = base64.StdEncoding.DecodeString(s)
		} else if s, ok := strings.CutPrefix(value, "go-keyring-encoded:"); ok {
			raw, err = hex.DecodeString(s)
		} else {
			return value, nil
		}
		if err != nil {
			return "", errors.New("invalid keychain encoding")
		}
		return string(raw), nil
	}
	set := func(value string) error {
		// Fixed identifiers and base64 are single security tokens. Use stdin
		// rather than argv, and don't overwrite a concurrent creator's key.
		cmd := exec.CommandContext(ctx, path, "-i")
		encoded := prefix + base64.StdEncoding.EncodeToString([]byte(value))
		cmd.Stdin = strings.NewReader("add-generic-password -s " + vaultService + " -a " + vaultAccount + " -w " + encoded + "\n")
		if err := cmd.Run(); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return errors.New("keychain creation failed")
		}
		return nil
	}
	return loadVaultKey(create, get, set)
}
