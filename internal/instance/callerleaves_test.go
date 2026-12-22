// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package instance

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/bans"
)

// A moderator who leaves the page while a slow command runs drops the RCON connection: every mute is forgotten.
func TestMutesSurviveACallerWhoLeavesDuringACommand(t *testing.T) {
	e := setup(t, nil)
	base := e.srv.CurrentHandler()
	e.srv.SetHandler(func(cmd string) ([][]string, string) {
		if cmd == "Slow" {
			time.Sleep(300 * time.Millisecond)
			return [][]string{{"ok"}}, ""
		}
		return base(cmd)
	})
	e.setPlayers([]string{"256", "Alice", "0", "20", "0", "0", "0", "0", "0", "1.1.1.1", "None"})
	eventually(t, "online", func() bool { return e.in.Summary().State == "online" })
	e.srv.Emit("RCON", "Command;", "Conn3", "executed:", "TextMute pid256")
	eventually(t, "muted", func() bool { p, ok := e.in.Player("256"); return ok && p.Muted })
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := e.in.Console(ctx, "Slow")
	t.Logf("console: %v", err)
	time.Sleep(100 * time.Millisecond)
	if !e.in.mutes.Is("256") {
		t.Errorf("mute of player 256 forgotten after a cancelled request; state now %s", e.in.Summary().State)
	}
}

// A moderator opens the command list and leaves the page while the help texts load (a few ms each): the RCON
// connection is dropped; a HWID-banned player who joins in the reconnect gap is not kicked.
func TestBannedPlayerIsKickedAfterTheCommandListPageWasClosed(t *testing.T) {
	e := setup(t, nil)
	base := e.srv.CurrentHandler()
	names := []string{"Help"}
	for i := 0; i < 60; i++ {
		names = append(names, "Cmd"+string(rune('A'+i%26))+string(rune('a'+i/26)))
	}
	e.srv.SetHandler(func(cmd string) ([][]string, string) {
		if cmd == "Help" {
			return [][]string{names}, ""
		}
		if strings.HasPrefix(cmd, "Help ") {
			time.Sleep(5 * time.Millisecond)
			return [][]string{{"does things. Syntax: x"}}, ""
		}
		return base(cmd)
	})
	if _, err := e.bans.Create(bans.Input{Identity: bans.Identity{HWID: "HW-BAD"}, Reason: "cheat", Reach: bans.ReachAll}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "online", func() bool { return e.in.Summary().State == "online" })
	time.Sleep(100 * time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond) // the tab is closed
	_, err := e.in.CommandsHelp(ctx)
	cancel()
	t.Logf("help: %v, state right after: %s", err, e.in.Summary().State)
	// the banned player joins while the panel reconnects
	e.srv.Emit("PLAYER", "Enter;", "GDI,300,Cheater", "from", "6.6.6.6", "hwid", "", "nosteam", "UUID", "")
	e.srv.Emit("PLAYER", "HWID;", "player", "GDI,300,Cheater", "hwid", "HW-BAD", "UUID", "")
	e.setPlayers([]string{"300", "Cheater", "0", "20", "0", "0", "0", "0", "0", "6.6.6.6", "None"})
	eventually(t, "back online with the player", func() bool {
		p, ok := e.in.Player("300")
		return ok && e.in.Summary().State == "online" && p.Name == "Cheater"
	})
	time.Sleep(500 * time.Millisecond)
	if len(e.kicks()) == 0 {
		t.Errorf("HWID-banned player not kicked: he joined in the gap a cancelled page request made")
	}
}
