// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package instance

import (
	"strconv"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/gamelog"
)

// A log that names ever new player numbers must not grow the identifiers without a limit; the newest stay.
func TestIdentsAreBounded(t *testing.T) {
	e := setup(t, nil)
	eventually(t, "online", func() bool { return e.in.Summary().State == "online" })
	now := time.Now()
	for n := 1; n <= MaxIdents+300; n++ {
		e.in.trackPlayer(gamelog.Event{Kind: gamelog.KindEnter, PlayerID: strconv.Itoa(n), Name: "P" + strconv.Itoa(n)}, now.Add(time.Duration(n)*time.Millisecond))
		e.in.mu.Lock()
		if d := e.in.idents[strconv.Itoa(n)]; d != nil {
			d.seen = now.Add(time.Duration(n) * time.Millisecond)
		}
		e.in.mu.Unlock()
	}
	e.in.mu.Lock()
	defer e.in.mu.Unlock()
	if len(e.in.idents) > MaxIdents {
		t.Errorf("%d identities kept, limit %d", len(e.in.idents), MaxIdents)
	}
	if e.in.idents[strconv.Itoa(MaxIdents+300)] == nil {
		t.Error("the newest player is not kept")
	}
	if e.in.idents["1"] != nil {
		t.Error("the oldest player is still kept")
	}
}

// A flood of ever new player numbers in the log does not push out somebody who is on the server (in the last player
// list): her identity stays, so a ban on it still reaches her.
func TestIdentOfAListedPlayerIsNeverEvicted(t *testing.T) {
	e := setup(t, nil)
	eventually(t, "online", func() bool { return e.in.Summary().State == "online" })
	e.setPlayers([]string{"256", "Alice", "0", "20", "0", "0", "0", "0", "0", "5.5.5.5", "None"})
	e.srv.Emit("PLAYER", "Enter;", "GDI,256,Alice", "from", "5.5.5.5", "hwid", "", "nosteam", "UUID", "")
	e.srv.Emit("PLAYER", "HWID;", "player", "GDI,256,Alice", "hwid", "HW-ALICE", "UUID", "UU-A")
	eventually(t, "alice listed", func() bool {
		p, ok := e.in.Player("256")
		return ok && p.HWID == "HW-ALICE" && e.in.Summary().Players == 1
	})
	now := time.Now()
	for k := 0; k < MaxIdents+100; k++ {
		e.in.trackPlayer(gamelog.Event{Kind: gamelog.KindEnter, PlayerID: strconv.Itoa(1000 + k), Name: "X" + strconv.Itoa(k)}, now.Add(time.Duration(k+1)*time.Millisecond))
	}
	e.in.mu.Lock()
	d := e.in.idents["256"]
	e.in.mu.Unlock()
	if d == nil || d.hwid != "HW-ALICE" {
		t.Fatalf("Alice's identity was evicted: %+v", d)
	}
}
