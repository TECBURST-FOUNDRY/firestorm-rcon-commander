// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Package textsafe holds the rules for text that people choose: what a name shown to other people may hold (display
// names, role names), what can be stored, and what of a name can be seen when it is searched for.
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

// Seen is s without the characters that take no room on the screen: what somebody reads and types when she looks for a
// name. Tab and line breaks stay. seenText() in web/src/i18n/bidi.ts is the same rule for the browser (the regular
// expression [\p{Cf}\p{DI}\p{Cc}]; DI adds these two tables to Cf); testdata/seen.json is checked against both.
func Seen(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= ' ' && r < 0x7f, r == '\t', r == '\n', r == '\r':
			return r
		case unicode.IsControl(r), unicode.In(r, unicode.Cf, unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector):
			return -1
		}
		return r
	}, s)
}

// Needle is a text somebody searches for. It is compared with what can be seen of a text, whatever the case.
type Needle struct {
	// Text is what is compared: lower case, "" matches everything.
	Text string
	raw  bool
}

// NewNeedle prepares a typed text. One that holds nothing but unseen characters is looked for as it is: a player may be
// called that, and it must not match everybody.
func NewNeedle(typed string) Needle {
	if t := strings.ToLower(strings.TrimSpace(Seen(typed))); t != "" {
		return Needle{Text: t}
	}
	return Needle{Text: strings.ToLower(strings.TrimSpace(typed)), raw: true}
}

// In reports whether hay holds the needle.
func (n Needle) In(hay string) bool {
	if !n.raw {
		hay = Seen(hay)
	}
	return strings.Contains(strings.ToLower(hay), n.Text)
}
