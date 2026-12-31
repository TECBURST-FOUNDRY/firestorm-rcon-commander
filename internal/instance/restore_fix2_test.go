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

// Review 2, F2: the id of a player who left is reused while the history lookup is under way; the new player keeps
// her own identifiers and is not kicked for the ban of the old one.
func TestRestoreDoesNotOverwriteANewPlayer(t *testing.T) {
	e := setup(t, func(c *Config, d *Deps) { d.PlayerEvery = time.Hour })
	e.settled(t)
	e.hist.Track("s1", gamelog.Event{Kind: gamelog.KindEnter, PlayerID: "9", Name: "Bob", Team: "GDI", IP: "10.0.0.9", HWID: "HW-BOB", UUID: "UU-BOB"}, time.Now())
	e.bans.Create(bans.Input{Name: "bob", Identity: bans.Identity{HWID: "HW-BOB"}, Reason: "hw"})
	e.setPlayers([]string{"9", "Bob", "0", "50", "100", "3", "1", "3.0", "200", "10.0.0.9", "None"})
	hit, release := storetest.PauseAfter(t, func(q string) bool { return strings.Contains(q, "ORDER BY id DESC LIMIT 1") })
	done := make(chan struct{})
	go func() { e.in.pollPlayers(context.Background()); close(done) }()
	<-hit
	e.srv.Emit("PLAYER", "Exit;", "GDI,9,Bob")
	e.srv.Emit("PLAYER", "Enter;", "GDI,9,Eve", "from", "5.5.5.5", "hwid", "HW-EVE", "UUID", "") // no UUID: Bob's must not fill the gap
	eventually(t, "Eve's identity in memory", func() bool {
		e.in.mu.Lock()
		defer e.in.mu.Unlock()
		d := e.in.idents["9"]
		return d != nil && d.name == "Eve"
	})
	release()
	<-done
	e.identitiesRead(t)
	e.in.mu.Lock()
	d := *e.in.idents["9"]
	e.in.mu.Unlock()
	if d.name != "Eve" || d.hwid != "HW-EVE" || d.uuid != "" || len(e.kicks()) != 0 {
		t.Errorf("Eve carries Bob's identity: name %q hwid %q uuid %q, kicks %v", d.name, d.hwid, d.uuid, e.kicks())
	}
}

// Review 2, F2: what the log delivered during the lookup is not overwritten by the (empty) stored value either.
func TestRestoreFillsOnlyEmptyFields(t *testing.T) {
	e := setup(t, func(c *Config, d *Deps) { d.PlayerEvery = time.Hour })
	e.settled(t)
	e.hist.Track("s1", gamelog.Event{Kind: gamelog.KindEnter, PlayerID: "9", Name: "Bob", Team: "GDI", IP: "10.0.0.9", UUID: "UU-OLD"}, time.Now())
	e.setPlayers([]string{"9", "Bob", "0", "50", "100", "3", "1", "3.0", "200", "10.0.0.9", "None"})
	hit, release := storetest.PauseAfter(t, func(q string) bool { return strings.Contains(q, "ORDER BY id DESC LIMIT 1") })
	done := make(chan struct{})
	go func() { e.in.pollPlayers(context.Background()); close(done) }()
	<-hit
	e.srv.Emit("PLAYER", "Enter;", "GDI,9,Bob", "from", "5.5.5.5", "hwid", "HW-NEW", "UUID", "UU-NEW")
	eventually(t, "the log's identifiers in memory", func() bool {
		e.in.mu.Lock()
		defer e.in.mu.Unlock()
		d := e.in.idents["9"]
		return d != nil && d.hwid == "HW-NEW"
	})
	release()
	<-done
	e.identitiesRead(t)
	e.in.mu.Lock()
	d := *e.in.idents["9"]
	e.in.mu.Unlock()
	if d.hwid != "HW-NEW" || d.uuid != "UU-NEW" {
		t.Errorf("the log's identifiers were overwritten: hwid %q uuid %q", d.hwid, d.uuid)
	}
}

// After a restart of the game the same name and number can be another person: her session in the history is not
// hers, so its HWID and UUID are not lent to the player who is on now (and a ban of the old person does not hit her).
func TestRestoreNeedsTheSameAddress(t *testing.T) {
	for _, tc := range []struct {
		histIP string
		want   bool
	}{{"10.0.0.9", true}, {"10.0.0.9:7777", true}, {"9.9.9.9", false}, {"", false}} {
		e := setup(t, func(c *Config, d *Deps) { d.PlayerEvery = time.Hour })
		e.settled(t)
		e.hist.Track("s1", gamelog.Event{Kind: gamelog.KindEnter, PlayerID: "9", Name: "Bob", Team: "GDI", IP: tc.histIP, HWID: "HW-BOB", UUID: "UU-BOB"}, time.Now())
		e.bans.Create(bans.Input{Name: "bob", Identity: bans.Identity{HWID: "HW-BOB"}, Reason: "hw"})
		e.setPlayers([]string{"9", "Bob", "0", "50", "100", "3", "1", "3.0", "200", "10.0.0.9", "None"})
		e.in.pollPlayers(context.Background())
		e.identitiesRead(t)
		if tc.want {
			eventually(t, "the kick", func() bool { return len(e.kicks()) == 1 })
		}
		p, _ := e.in.Player("9")
		if got := p.HWID == "HW-BOB" && p.UUID == "UU-BOB"; got != tc.want {
			t.Errorf("session from %q: restored=%v (hwid %q uuid %q)", tc.histIP, got, p.HWID, p.UUID)
		}
		if got := len(e.kicks()) == 1; got != tc.want {
			t.Errorf("session from %q: kicked=%v", tc.histIP, got)
		}
	}
}
