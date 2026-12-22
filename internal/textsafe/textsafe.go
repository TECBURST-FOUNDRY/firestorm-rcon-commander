// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Package textsafe holds the one rule for text that people type into names
// shown to other people (display names, role names).
package textsafe

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Plain reports whether s has no control character (Cc), no Unicode format
// character (Cf: zero-width characters, bidi overrides, joiners, BOM) and no
// line or paragraph separator (Zl, Zp). Such characters let a name look like
// another one or hide text in logs.
func Plain(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) {
			return false
		}
	}
	return true
}

// Clean makes free text storable on both databases: NUL is removed and invalid UTF-8 is replaced by U+FFFD.
// PostgreSQL refuses both (SQLSTATE 22021) where SQLite accepts them. It is the one definition: store.CleanText
// is this function, and the game log applies it where a line is taken apart.
func Clean(s string) string {
	if utf8.ValidString(s) && strings.IndexByte(s, 0) < 0 {
		return s
	}
	return strings.ReplaceAll(strings.ToValidUTF8(s, "\uFFFD"), "\x00", "")
}

// Cut shortens s to at most max bytes without splitting a character.
func Cut(s string, max int) string {
	if len(s) <= max {
		return s
	}
	for max > 0 && !utf8.RuneStart(s[max]) {
		max--
	}
	return s[:max]
}
