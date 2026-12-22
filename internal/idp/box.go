// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package idp

import "github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/secretbox"

// KeyFile is the name of the secret key file in the data directory (mode 0600).
const KeyFile = "provider-secret-key"

// Box encrypts secrets at rest (provider client secrets, refresh tokens); see internal/secretbox.
type Box = secretbox.Box

// ErrBox is returned for a ciphertext that does not open.
var ErrBox = secretbox.ErrBox

// NewBox loads or creates the key in dir.
func NewBox(dir string) (*Box, error) { return secretbox.New(dir, KeyFile) }

// NewBoxFromKey builds a box from a 32-byte key.
func NewBoxFromKey(key []byte) (*Box, error) { return secretbox.NewFromKey(key) }

func secretAAD(providerID string) string { return "provider:" + providerID + ":client_secret" }
func refreshAAD(userID string) string    { return "identity:" + userID + ":refresh_token" }
