// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package textsafe

import "testing"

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
