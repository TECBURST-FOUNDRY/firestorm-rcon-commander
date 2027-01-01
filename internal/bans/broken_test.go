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

// A ban whose tags can be read in part holds on the servers with those tags.
func TestPartlyBrokenTagsOfABanStillHold(t *testing.T) {
	s, _ := newSvc(t)
	if _, err := s.Create(Input{Name: "A", Identity: Identity{HWID: "A"}, Reason: "x", Reach: ReachTags, Tags: []string{"eu", "us"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.DB.Exec(`UPDATE bans SET tags='["eu", 7]'`); err != nil {
		t.Fatal(err)
	}
	if err := s.Reload(); err != nil {
		t.Fatal(err)
	}
	if s.Match("s1", []string{"eu"}, Identity{HWID: "A"}) == nil {
		t.Error("the ban holds nowhere")
	}
	if s.Match("s2", []string{"us"}, Identity{HWID: "A"}) != nil || s.Match("s3", []string{""}, Identity{HWID: "A"}) != nil {
		t.Error("the ban holds where nothing says so")
	}
}
