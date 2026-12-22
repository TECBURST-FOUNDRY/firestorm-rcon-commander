// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package announce

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"unicode/utf8"
)

// The UI shows the line before it is sent and is tested against the same file (web/src/lib/announce.test.ts).
func TestLine(t *testing.T) {
	raw, err := os.ReadFile("testdata/lines.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Kind, Name, Reason, Line string
		Minutes                  int
	}
	if err := json.Unmarshal(raw, &cases); err != nil || len(cases) == 0 {
		t.Fatal(len(cases), err)
	}
	for _, c := range cases {
		if got := Line(c.Kind, c.Name, c.Reason, c.Minutes); got != c.Line {
			t.Errorf("%s %q %q %d:\n got %q\nwant %q", c.Kind, c.Name, c.Reason, c.Minutes, got, c.Line)
		}
	}
}

func FuzzLineIsPlain(f *testing.F) {
	f.Add("a|b", "c;d\n")
	f.Add("\xff\xfe", "<b>")
	f.Fuzz(func(t *testing.T, name, reason string) {
		for _, kind := range []string{Ban, Kick, Mute} {
			l := Line(kind, name, reason, 60)
			if strings.ContainsAny(l, "|;\\\"`<>&$%{}^\r\n\t\x00") || !utf8.ValidString(l) || utf8.RuneCountInString(l) > 200 {
				t.Fatalf("%q", l)
			}
		}
	})
}
