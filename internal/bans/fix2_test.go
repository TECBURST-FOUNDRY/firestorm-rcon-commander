// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package bans

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

// Review 2, F1: every text field of a ban is cleaned, so PostgreSQL does not refuse it (NUL: 22021) and the stored
// value is the one the history holds.
func TestCreateCleansEveryTextField(t *testing.T) {
	s, _ := newSvc(t)
	b, err := s.Create(Input{Name: "Che\x00ater", Reason: "bad\xffreason", CreatedBy: "ad\x00min",
		Identity: Identity{HWID: "HW\x00X", SteamID: "0x\x0001", UUID: "U\xffU", IP: "1.2.3.\x004"}, Reach: ReachTags, Tags: []string{"t\x00ag"}})
	if err != nil {
		t.Fatal(err)
	}
	for name, v := range map[string]string{"name": b.Name, "reason": b.Reason, "createdBy": b.CreatedBy, "hwid": b.HWID,
		"steam": b.SteamID, "uuid": b.UUID, "ip": b.IP, "tag": b.Tags[0]} {
		if strings.ContainsRune(v, 0) || !utf8.ValidString(v) {
			t.Errorf("%s not cleaned: %q", name, v)
		}
	}
	if b.HWID != "HWX" || b.Name != "Cheater" {
		t.Errorf("hwid %q name %q", b.HWID, b.Name)
	}
	if s.Match("s1", []string{"tag"}, Identity{HWID: "HWX"}) == nil {
		t.Error("the cleaned ban does not match the cleaned identity")
	}
}

// Review 2, F1: a ban stored before cleaning (SQLite accepted the NUL) is compared in its cleaned form.
func TestOldBanWithNULMatchesTheCleanedIdentity(t *testing.T) {
	storetest.SkipOnPostgres(t, "PostgreSQL refuses a NUL in text; such a row cannot exist there")
	s, _ := newSvc(t)
	if _, err := s.db.DB.Exec(`INSERT INTO bans(name,hwid,steam_id,uuid,ip,match_ip,reason,server_id,created_at,reach,tags,created_by) VALUES('n',?,'','','',0,'r',NULL,'2026-12-19T12:00:00Z','all','[]','a')`, "HW\x00X"); err != nil {
		t.Fatal(err)
	}
	if err := s.Reload(); err != nil {
		t.Fatal(err)
	}
	if s.Match("s1", nil, Identity{HWID: "HWX"}) == nil {
		t.Error("an old ban with NUL in the HWID does not match the cleaned identity")
	}
}
