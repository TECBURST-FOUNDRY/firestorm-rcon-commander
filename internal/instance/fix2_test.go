// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package instance

import (
	"context"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/bans"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/gamelog"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

// Review 2, F1: a name with NUL or invalid UTF-8 is stored cleaned; the identity restored after a restart must
// still be found, and a HWID ban must kick the player.
func TestNameWithNULIsRestoredAfterARestart(t *testing.T) {
	for _, name := range []string{"Cheater", "Che\x00ater", "Che\xffater"} {
		e := setup(t, func(c *Config, d *Deps) { d.PlayerEvery = time.Hour })
		e.settled(t)
		e.hist.Track("s1", gamelog.Event{Kind: gamelog.KindEnter, PlayerID: "9", Name: gamelog.Unescape(name), Team: "GDI", IP: "10.0.0.9", HWID: "HW-BAD"}, time.Now())
		e.bans.Create(bans.Input{Name: "x", Identity: bans.Identity{HWID: "HW-BAD"}, Reason: "hw"})
		e.setPlayers([]string{"9", name, "0", "50", "100", "3", "1", "3.0", "200", "10.0.0.9", "None"})
		e.in.pollPlayers(context.Background())
		eventually(t, "kick of the banned HWID, name "+name, func() bool { return len(e.kicks()) == 1 })
	}
}

// Review 2, F1: a ban made from a history row (the stored, cleaned value) matches the player who is on the server
// now, although the game sent a HWID with NUL.
func TestHwidWithNULMatchesABanMadeFromTheHistoryRow(t *testing.T) {
	e := setup(t, nil)
	eventually(t, "online", func() bool { return e.in.Summary().State == "online" })
	e.srv.Emit("PLAYER", "Enter;", "GDI,9,First", "from", "9.9.9.9", "hwid", "HW\x00X", "UUID", "")
	var hw string
	eventually(t, "history row", func() bool {
		s, ok := e.hist.Latest("s1", "9")
		hw = s.HWID
		return ok
	})
	if hw != "HWX" {
		t.Fatalf("stored HWID %q", hw)
	}
	e.bans.Create(bans.Input{Name: "x", Identity: bans.Identity{HWID: hw}, Reason: "hw"})
	e.srv.Emit("PLAYER", "Enter;", "GDI,10,Second", "from", "5.5.5.5", "hwid", "HW\x00X", "UUID", "")
	eventually(t, "kick of the second player", func() bool { return len(e.kicks()) >= 1 })
}

// Review 3: a row from before the cleaning holds the raw name; it is still found for the player on the server.
func TestOldRowWithARawNameIsStillFound(t *testing.T) {
	storetest.SkipOnPostgres(t, "PostgreSQL cannot hold such a row")
	e := setup(t, func(c *Config, d *Deps) { d.PlayerEvery = time.Hour })
	e.settled(t)
	e.hist.Track("s1", gamelog.Event{Kind: gamelog.KindEnter, PlayerID: "9", Name: "x", Team: "GDI", IP: "10.0.0.9", HWID: "HW-BAD"}, time.Now())
	if _, err := e.st.DB.Exec(`UPDATE player_sessions SET name=? WHERE player_id='9'`, "Che\x00ater"); err != nil {
		t.Fatal(err)
	}
	e.bans.Create(bans.Input{Name: "x", Identity: bans.Identity{HWID: "HW-BAD"}, Reason: "hw"})
	e.setPlayers([]string{"9", "Che\x00ater", "0", "50", "100", "3", "1", "3.0", "200", "10.0.0.9", "None"})
	e.in.pollPlayers(context.Background())
	eventually(t, "kick of the banned HWID", func() bool { return len(e.kicks()) == 1 })
}
