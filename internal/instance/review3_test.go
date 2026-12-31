// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package instance

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/bans"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/gamelog"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

// Review 1 of the PostgreSQL PR, B4: enforcing a ban never waits for the database. The history writes hang here;
// the join of a banned player is still answered with a kick.
func TestBanIsEnforcedWhileTheHistoryDatabaseHangs(t *testing.T) {
	e := setup(t, nil)
	e.bans.Create(bans.Input{Name: "x", Identity: bans.Identity{SteamID: "0xBAD"}, Reason: "cheating"})
	eventually(t, "online", func() bool { return e.in.Summary().State == "online" })
	storetest.Hang(t, e.st, func(q string) bool { return strings.Contains(q, "player_sessions") || strings.Contains(q, "modlog") })
	e.srv.Emit("PLAYER", "Enter;", "GDI,9,Cheater", "from", "5.5.5.5", "hwid", "steamid 0xbad", "UUID", "")
	eventually(t, "kick on join", func() bool { return len(e.kicks()) >= 1 })
	// a second join (another player) is checked too, although the first event's history write is stuck
	e.bans.Create(bans.Input{Name: "y", Identity: bans.Identity{SteamID: "0xBAD2"}, Reason: "again"})
	e.srv.Emit("PLAYER", "Enter;", "GDI,10,Second", "from", "5.5.5.6", "hwid", "steamid 0xbad2", "UUID", "")
	eventually(t, "second kick", func() bool { return len(e.kicks()) >= 2 })
}

// S6: players already on the server when the panel starts are looked up in the history; a failed read must not
// be taken for "no history" (the identity would stay empty for the whole visit and HWID bans would not match).
func TestFailedHistoryReadIsRetriedAndTheBanStillApplies(t *testing.T) {
	e := setup(t, func(c *Config, d *Deps) { d.PlayerEvery = time.Hour })
	e.settled(t)
	e.hist.Track("s1", gamelog.Event{Kind: gamelog.KindEnter, PlayerID: "9", Name: "Cheater", Team: "GDI", IP: "10.0.0.9", HWID: "HW-BAD"}, time.Now())
	e.bans.Create(bans.Input{Name: "x", Identity: bans.Identity{HWID: "HW-BAD"}, Reason: "hw"})
	cheater := []string{"9", "Cheater", "0", "50", "100", "3", "1", "3.0", "200", "10.0.0.9", "None"}
	e.setPlayers(cheater)
	storetest.FailNthTable(t, e.st, 1, "player_sessions") // the first read of the history fails
	e.in.pollPlayers(context.Background())
	e.identitiesRead(t)
	if len(e.kicks()) != 0 {
		t.Fatal("kicked without the identifiers")
	}
	e.in.pollPlayers(context.Background()) // the next poll asks again
	eventually(t, "kick after the retry", func() bool { return len(e.kicks()) == 1 })
}
