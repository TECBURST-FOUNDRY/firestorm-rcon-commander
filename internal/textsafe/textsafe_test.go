// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package textsafe

import (
	"encoding/json"
	"os"
	"strconv"
	"testing"
)

func TestPlain(t *testing.T) {
	for _, ok := range []string{"", "Max Müller", "Jörg Ørsted", "管理者", "A b-c_d.e"} {
		if !Plain(ok) {
			t.Errorf("%q refused", ok)
		}
	}
	for _, bad := range []string{"a\x00b", "a\nb", "a\tb", "a\x1bb", "a\u200bb", "a\u202eb", "a\u2066b", "a\u200db", string(rune(0xFEFF)) + "a", "a\u2028b", "a\u2029b", "a\u00adb"} {
		if Plain(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
}

type seenFixture struct {
	Unseen, Kept []string
	Search       []struct {
		What, Name, Typed string
		Found             bool
	}
}

// testdata/seen.json is read by the browser's test too (web/src/i18n/bidi.test.ts): both leave out the same characters.
func TestSeenAndNeedle(t *testing.T) {
	var f seenFixture
	raw, err := os.ReadFile("testdata/seen.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &f); err != nil || len(f.Unseen) == 0 || len(f.Kept) == 0 || len(f.Search) == 0 {
		t.Fatalf("fixture: %v", err)
	}
	char := func(hex string) string {
		n, err := strconv.ParseUint(hex, 16, 32)
		if err != nil {
			t.Fatal(err)
		}
		return string(rune(n))
	}
	for _, c := range f.Unseen {
		if got := Seen("a" + char(c) + "b"); got != "ab" {
			t.Errorf("U+%s can be seen: %q", c, got)
		}
	}
	for _, c := range f.Kept {
		if got := Seen(char(c)); got != char(c) {
			t.Errorf("U+%s is gone: %q", c, got)
		}
	}
	for _, c := range f.Search {
		if got := NewNeedle(c.Typed).In(c.Name); got != c.Found {
			t.Errorf("%s: %q in %q = %v", c.What, c.Typed, c.Name, got)
		}
	}
}

// A text of nothing but unseen characters finds the names that hold it, not everybody; no text finds everybody.
func TestNeedleOfUnseenCharacters(t *testing.T) {
	n := NewNeedle(" \u2069\u202e ")
	if n.Text == "" || n.In("Kane") || !n.In("a\u2069\u202eb") {
		t.Errorf("%+v", n)
	}
	if n := NewNeedle("  "); n.Text != "" || !n.In("Kane") {
		t.Errorf("%+v", n)
	}
}
