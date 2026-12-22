// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package instance

import "testing"

func TestParseHelp(t *testing.T) {
	for _, c := range []struct{ in, desc, syntax string }{
		{"Kicks a player from the server. Syntax: Kick <PlayerID> [Reason]", "Kicks a player from the server.", "Kick <PlayerID> [Reason]"},
		{"  Shows the rotation.  ", "Shows the rotation.", ""},
		{"Syntax: Ping", "", "Ping"},
		{"", "", ""},
	} {
		d, s := ParseHelp(c.in)
		if d != c.desc || s != c.syntax {
			t.Errorf("%q -> %q | %q", c.in, d, s)
		}
	}
}
