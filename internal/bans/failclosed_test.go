// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package bans

import (
	"testing"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

// Bans are matched from memory; a re-read that fails keeps the list instead of emptying it, and a ban that could not
// be stored is not reported as made.
func TestBanListSurvivesAFailingDatabase(t *testing.T) {
	s, _ := newSvc(t)
	if _, err := s.Create(Input{Identity: Identity{HWID: "H1"}, Reason: "x"}); err != nil {
		t.Fatal(err)
	}
	storetest.FailAll(t, s.db)
	if s.Match("a", nil, Identity{HWID: "h1"}) == nil {
		t.Fatal("a ban stopped matching")
	}
	if err := s.Reload(); err == nil {
		t.Fatal("a failed re-read was not reported")
	}
	if s.Match("a", nil, Identity{HWID: "h1"}) == nil {
		t.Fatal("a failed re-read emptied the ban list")
	}
	if _, err := s.Create(Input{Identity: Identity{HWID: "H2"}, Reason: "y"}); err == nil {
		t.Fatal("a ban that was not stored was reported as made")
	}
	if s.Match("a", nil, Identity{HWID: "h2"}) != nil {
		t.Fatal("a ban that was not stored is enforced in memory only")
	}
}
