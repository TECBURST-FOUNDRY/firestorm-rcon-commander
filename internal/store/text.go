// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package store

import "github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/textsafe"

// CleanText makes free text storable on both databases: NUL is removed and invalid UTF-8 is replaced by U+FFFD
// (textsafe.Clean). PostgreSQL refuses both (SQLSTATE 22021) where SQLite accepts them, so a player name, a chat
// line or a request path would otherwise be a row that can never be written. Use it wherever text of players,
// requests or old rows is stored; it is applied on SQLite too, so both databases hold the same.
func CleanText(s string) string { return textsafe.Clean(s) }

// Storable says whether free text can be stored as it is (CleanText would not change it). Text that is not, typed
// as a login name or a search, cannot match anything in the database: ask it nothing (PostgreSQL would answer with an
// error for the value, and the request would be a 500).
func Storable(s string) bool { return textsafe.Clean(s) == s }
