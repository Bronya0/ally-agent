//go:build !windows

// SPDX-License-Identifier: GPL-3.0-only
package chatgpt

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"

	"github.com/zalando/go-keyring"
)

type systemProtector struct{ cache secureAEADCache }

var processSystemProtector systemProtector

func NewSystemProtector() Protector { return &processSystemProtector }

const (
	vaultService = "io.github.bronya0.ally.chatgpt"
	vaultAccount = "vault-key-v1"
)

// Use the system keyring only. Never substitute a file-based master key.
func secureAEAD(create bool) (cipher.AEAD, error) {
	encoded, err := vaultKey(create)
	if err != nil {
		return nil, err
	}
	key, err := base64.RawStdEncoding.DecodeString(encoded)
	if err != nil || len(key) != 32 {
		return nil, errors.New("invalid secure storage key")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func keyringVaultKey(create bool) (string, error) {
	return loadVaultKey(create,
		func() (string, error) { return keyring.Get(vaultService, vaultAccount) },
		func(value string) error { return keyring.Set(vaultService, vaultAccount, value) })
}

func loadVaultKey(create bool, get func() (string, error), set func(string) error) (string, error) {
	encoded, err := get()
	if errors.Is(err, keyring.ErrNotFound) && create {
		key := make([]byte, 32)
		if _, err = rand.Read(key); err != nil {
			return "", err
		}
		encoded = base64.RawStdEncoding.EncodeToString(key)
		err = set(encoded)
	}
	if err != nil {
		return "", err
	}
	return encoded, nil
}

func (p *systemProtector) Seal(data []byte) ([]byte, error) {
	aead, err := p.cache.get(true, secureAEAD)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err = rand.Read(nonce); err != nil {
		return nil, err
	}
	return aead.Seal(nonce, nonce, data, []byte("Ally ChatGPT vault v1")), nil
}
func (p *systemProtector) Open(data []byte) ([]byte, error) {
	aead, err := p.cache.get(false, secureAEAD)
	if err != nil {
		return nil, err
	}
	if len(data) < aead.NonceSize() {
		return nil, errors.New("invalid secure record")
	}
	return aead.Open(nil, data[:aead.NonceSize()], data[aead.NonceSize():], []byte("Ally ChatGPT vault v1"))
}
