// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Package secretbox encrypts secrets at rest with AES-256-GCM (provider secrets, two-factor secrets, RCON passwords).
package secretbox

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/keyfile"
)

// Box encrypts secrets at rest (provider client secrets, refresh tokens, RCON passwords) with
// AES-256-GCM. The additional data names the row and field, so a ciphertext
// cannot be moved to another row.
type Box struct{ aead cipher.AEAD }

// ErrBox is returned for a ciphertext that does not open.
var ErrBox = errors.New("secretbox: cannot decrypt")

// New loads or creates the key file name in dir.
func New(dir, name string) (*Box, error) {
	k, err := keyfile.Load(dir, name)
	if err != nil {
		return nil, err
	}
	return NewFromKey(k)
}

// NewFromKey builds a box from a 32-byte key.
func NewFromKey(key []byte) (*Box, error) {
	blk, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	g, err := cipher.NewGCM(blk)
	if err != nil {
		return nil, err
	}
	return &Box{aead: g}, nil
}

// Seal returns base64(nonce || ciphertext).
func (b *Box) Seal(plain, aad string) (string, error) {
	n := make([]byte, b.aead.NonceSize())
	if _, err := rand.Read(n); err != nil {
		return "", err
	}
	return base64.RawStdEncoding.EncodeToString(b.aead.Seal(n, n, []byte(plain), []byte(aad))), nil
}

// Open decrypts what Seal made for the same aad.
func (b *Box) Open(sealed, aad string) (string, error) {
	raw, err := base64.RawStdEncoding.DecodeString(sealed)
	if err != nil || len(raw) < b.aead.NonceSize() {
		return "", ErrBox
	}
	n, ct := raw[:b.aead.NonceSize()], raw[b.aead.NonceSize():]
	p, err := b.aead.Open(nil, n, ct, []byte(aad))
	if err != nil {
		return "", ErrBox
	}
	return string(p), nil
}
