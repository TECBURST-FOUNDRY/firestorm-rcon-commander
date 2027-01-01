// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package bans

import "testing"

// A ban whose origin cannot be read has an unknown one, not none; the other bans are loaded all the same.
func TestBrokenOriginIsUnknown(t *testing.T) {
	s, _ := newSvc(t)
	for _, hw := range []string{"A", "B"} {
		if _, err := s.Create(Input{Name: hw, Identity: Identity{HWID: hw}, Reason: "x"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.db.DB.Exec(`UPDATE bans SET sources='["s1"' WHERE hwid='A'`); err != nil {
		t.Fatal(err)
	}
	if err := s.Reload(); err != nil {
		t.Fatal(err)
	}
	a, b := s.Match("eu1", nil, Identity{HWID: "A"}), s.Match("eu1", nil, Identity{HWID: "B"})
	if a == nil || !a.SourcesUnknown || b == nil {
		t.Fatalf("%+v %+v", a, b)
	}
}
