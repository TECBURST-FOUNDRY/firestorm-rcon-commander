// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package store

import "testing"

func TestCleanText(t *testing.T) {
	cases := map[string]string{
		"plain":               "plain",
		"ünï \u2063 ａｄ":       "ünï \u2063 ａｄ",
		"a\x00b":              "ab",
		"\x00":                "",
		"/api/roles/\xff\x00": "/api/roles/�",
		"x\xc3":               "x�",
	}
	for in, want := range cases {
		if got := CleanText(in); got != want {
			t.Errorf("CleanText(%q) = %q, want %q", in, got, want)
		}
	}
}
