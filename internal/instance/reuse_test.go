// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package instance

import (
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/bans"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/gamelog"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rcon"
)

// The game restarts while the panel cannot read the log; afterwards somebody else has the same player number.
func TestReusedNumberAfterAGapGetsItsOwnHistoryRow(t *testing.T) {
	e := setup(t, nil)
	eventually(t, "online", func() bool { return e.in.Summary().State == "online" })
	e.setPlayers([]string{"256", "Alice", "0", "20", "0", "0", "0", "0", "0", "1.1.1.1", "None"})
	e.srv.Emit("PLAYER", "Enter;", "GDI,256,Alice", "from", "1.1.1.1", "hwid", "", "nosteam", "UUID", "")
	e.srv.Emit("PLAYER", "HWID;", "player", "GDI,256,Alice", "hwid", "HW-ALICE", "UUID", "UU-A")
	eventually(t, "alice", func() bool { p, ok := e.in.Player("256"); return ok && p.HWID == "HW-ALICE" })
	e.hist.Wait()
	// game restart: connection lost; Bob joins with number 256 before the panel is back
	e.setPlayers([]string{"256", "Bob", "1", "20", "0", "0", "0", "0", "0", "2.2.2.2", "None"})
	e.srv.DropAll()
	eventually(t, "back with bob", func() bool {
		p, ok := e.in.Player("256")
		return ok && p.Name == "Bob" && e.in.Summary().State == "online"
	})
	time.Sleep(200 * time.Millisecond)
	e.srv.Emit("PLAYER", "ChangeName;", "Nod,256,Bob", "to:", "Bobby")
	e.srv.Emit("PLAYER", "Exit;", "Nod,256,Bobby")
	time.Sleep(200 * time.Millisecond)
	e.hist.Wait()
	all, _, err := e.hist.SearchAll("", 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range all {
		t.Logf("row %d pid=%s name=%q ip=%s hwid=%s joined=%s left=%v", s.ID, s.PlayerID, s.Name, s.IP, s.HWID, s.JoinedAt, s.LeftAt)
		if s.HWID == "HW-ALICE" && s.Name != "Alice" {
			t.Errorf("Alice's session now carries Bob's name %q (a ban from this row takes Alice's HWID under Bob's name)", s.Name)
		}
	}
	if len(all) != 2 {
		t.Fatalf("%d rows, want Alice's and Bob's", len(all))
	}
	for _, s := range all {
		if s.Name == "Alice" && (s.LeftAt == nil || s.IP != "1.1.1.1") {
			t.Errorf("Alice's row: %+v", s)
		}
		if s.Name == "Bobby" && (s.IP != "2.2.2.2" || s.HWID != "" || s.LeftAt == nil) {
			t.Errorf("Bob's row: %+v", s)
		}
	}
}

// A plain reconnect (the game went on, the numbers are the same) leaves one row per player.
func TestReconnectKeepsTheRowOfTheSamePerson(t *testing.T) {
	e := setup(t, nil)
	eventually(t, "online", func() bool { return e.in.Summary().State == "online" })
	e.setPlayers([]string{"256", "Alice", "0", "20", "0", "0", "0", "0", "0", "1.1.1.1", "None"}, []string{"257", "Carl", "1", "20", "0", "0", "0", "0", "0", "3.3.3.3", "None"})
	e.srv.Emit("PLAYER", "Enter;", "GDI,256,Alice", "from", "1.1.1.1", "hwid", "", "nosteam", "UUID", "")
	e.srv.Emit("PLAYER", "HWID;", "player", "GDI,256,Alice", "hwid", "HW-ALICE", "UUID", "UU-A")
	e.srv.Emit("PLAYER", "Enter;", "Nod,257,Carl", "from", "3.3.3.3", "hwid", "", "nosteam", "UUID", "")
	eventually(t, "both known", func() bool { p, ok := e.in.Player("256"); return ok && p.HWID == "HW-ALICE" })
	e.hist.Wait()
	// the connection drops; nothing changes
	e.setPlayers([]string{"256", "Alice", "0", "20", "0", "0", "0", "0", "0", "1.1.1.1", "None"}, []string{"257", "Carl", "1", "20", "0", "0", "0", "0", "0", "3.3.3.3", "None"})
	e.srv.DropAll()
	eventually(t, "back", func() bool {
		p, ok := e.in.Player("256")
		return ok && p.HWID == "HW-ALICE" && e.in.Summary().State == "online"
	})
	time.Sleep(200 * time.Millisecond)
	e.hist.Wait()
	all, _, err := e.hist.SearchAll("", 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 {
		for _, s := range all {
			t.Logf("row %d pid=%s name=%q ip=%s hwid=%s left=%v", s.ID, s.PlayerID, s.Name, s.IP, s.HWID, s.LeftAt)
		}
		t.Fatalf("%d rows after a plain reconnect, want 2", len(all))
	}
	for _, s := range all {
		if s.LeftAt != nil {
			t.Errorf("row %d (%s) was closed by the reconnect", s.ID, s.Name)
		}
		if s.PlayerID == "256" && (s.Name != "Alice" || s.HWID != "HW-ALICE") {
			t.Errorf("Alice's row: name %q hwid %q", s.Name, s.HWID)
		}
	}
}

// A player who left while the connection was away is shown as gone at the time the connection was lost, not at the time
// of the first poll after the reconnect.
func TestVisitEndsWhenTheConnectionWasLostNotWhenItCameBack(t *testing.T) {
	e := setup(t, func(c *Config, d *Deps) { d.PlayerEvery = 20 * time.Millisecond })
	eventually(t, "online", func() bool { return e.in.Summary().State == "online" })
	e.setPlayers([]string{"256", "Alice", "0", "20", "0", "0", "0", "0", "0", "1.1.1.1", "None"})
	e.srv.Emit("PLAYER", "Enter;", "GDI,256,Alice", "from", "1.1.1.1", "hwid", "", "nosteam", "UUID", "")
	eventually(t, "alice", func() bool { _, ok := e.in.Player("256"); return ok })
	e.hist.Wait()
	e.setPlayers()
	e.srv.DropAll()
	lost := time.Now()
	eventually(t, "lost", func() bool { return e.in.Summary().State != "online" })
	eventually(t, "back", func() bool { return e.in.Summary().State == "online" })
	eventually(t, "the visit is closed", func() bool {
		e.hist.Wait()
		all, _, _ := e.hist.SearchAll("", 10, 0)
		return len(all) == 1 && all[0].LeftAt != nil
	})
	back := time.Now()
	e.hist.Wait()
	all, _, _ := e.hist.SearchAll("", 10, 0)
	if len(all) != 1 || all[0].LeftAt == nil {
		t.Fatalf("rows %+v", all)
	}
	if gap := back.Sub(*all[0].LeftAt); gap < 700*time.Millisecond && back.Sub(lost) > time.Second {
		t.Errorf("the visit ends %v before the panel looked again; the connection was lost %v before that", gap, back.Sub(lost))
	}
}

// Another person behind the same address (a household, a carrier NAT) who gets a number after a restart of the game
// must not inherit the identifiers of the person who had it: a ban on the first must not reach the second.
func TestSharedAddressReuseDoesNotLendIdentifiers(t *testing.T) {
	e := setup(t, nil)
	eventually(t, "online", func() bool { return e.in.Summary().State == "online" })
	e.setPlayers([]string{"256", "Alice", "0", "20", "0", "0", "0", "0", "0", "5.5.5.5", "None"})
	e.srv.Emit("PLAYER", "Enter;", "GDI,256,Alice", "from", "5.5.5.5", "hwid", "", "nosteam", "UUID", "")
	e.srv.Emit("PLAYER", "HWID;", "player", "GDI,256,Alice", "hwid", "HW-ALICE", "UUID", "UU-A")
	eventually(t, "alice", func() bool { p, ok := e.in.Player("256"); return ok && p.HWID == "HW-ALICE" })
	e.hist.Wait()
	// the game restarted: Bob, behind the same address, holds 256
	e.setPlayers([]string{"256", "Bob", "1", "20", "0", "0", "0", "0", "0", "5.5.5.5", "None"})
	e.srv.DropAll()
	eventually(t, "back with bob", func() bool {
		p, ok := e.in.Player("256")
		return ok && p.Name == "Bob" && e.in.Summary().State == "online"
	})
	time.Sleep(200 * time.Millisecond)
	e.hist.Wait()
	if _, err := e.bans.Create(bans.Input{Name: "Alice", Identity: bans.Identity{HWID: "HW-ALICE"}, Reason: "x", Reach: "all"}); err != nil {
		t.Fatal(err)
	}
	before := len(e.kicks())
	e.srv.DropAll() // a plain reconnect
	time.Sleep(100 * time.Millisecond)
	eventually(t, "back", func() bool {
		p, ok := e.in.Player("256")
		return ok && p.Name == "Bob" && e.in.Summary().State == "online"
	})
	time.Sleep(500 * time.Millisecond)
	p, _ := e.in.Player("256")
	if p.HWID == "HW-ALICE" || len(e.kicks()) > before {
		t.Errorf("Bob carries Alice's HWID (%q) or was kicked by her ban: %v", p.HWID, e.kicks()[before:])
	}
}

// When the connection is lost again before the first poll after a reconnect ran, the visits that ended unseen ended
// at the first loss.
func TestLostAtKeepsTheFirstLoss(t *testing.T) {
	e := setup(t, func(c *Config, d *Deps) { d.PlayerEvery = time.Hour })
	e.settled(t)
	e.in.mu.Lock()
	e.in.state, e.in.lostAt = rcon.StateOnline, time.Time{}
	e.in.mu.Unlock()
	e.in.onState(rcon.StateOffline, rcon.Banner{})
	e.in.mu.Lock()
	first := e.in.lostAt
	e.in.state = rcon.StateOnline // back for a moment, then lost again before a poll
	e.in.mu.Unlock()
	time.Sleep(20 * time.Millisecond)
	e.in.onState(rcon.StateOffline, rcon.Banner{})
	e.in.mu.Lock()
	second := e.in.lostAt
	e.in.mu.Unlock()
	if first.IsZero() || !second.Equal(first) {
		t.Errorf("lostAt moved from %v to %v", first, second)
	}
}

// A HWID line for a number that arrives after the reconnect and before the first player list belongs to whoever
// holds the number now: it is not written into the row of the person who had it before, yet it is the live identity.
func TestHWIDLineBeforeTheFirstListDoesNotReachTheRowBefore(t *testing.T) {
	e := setup(t, func(c *Config, d *Deps) { d.PlayerEvery = time.Hour })
	e.settled(t)
	e.hist.Track("s1", gamelog.Event{Kind: gamelog.KindEnter, PlayerID: "5", Name: "Alice", IP: "1.1.1.1"}, time.Now().Add(-time.Hour))
	e.hist.Track("s1", gamelog.Event{Kind: gamelog.KindHWID, PlayerID: "5", HWID: "HW-ALICE"}, time.Now().Add(-time.Hour))
	time.Sleep(10 * time.Millisecond)
	e.in.onState(rcon.StateOnline, rcon.Banner{}) // the connection came back (as after a loss)
	e.in.trackPlayer(gamelog.Event{Kind: gamelog.KindHWID, PlayerID: "5", Name: "Bob", HWID: "HW-BOB"}, time.Now())
	e.in.mu.Lock()
	live := e.in.idents["5"]
	e.in.mu.Unlock()
	if live == nil || live.hwid != "HW-BOB" {
		t.Fatalf("the live identity must not wait for the history: %+v", live)
	}
	e.hist.Wait()
	s, _ := e.hist.Latest("s1", "5")
	if s.HWID != "HW-ALICE" {
		t.Errorf("Alice's row: hwid %q, want HW-ALICE", s.HWID)
	}
}
