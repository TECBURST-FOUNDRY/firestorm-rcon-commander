// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package instance

import (
	"testing"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rcon"
)

// 0 players says something only once the game has sent its list: not while it is away, and not between the connection
// and the first list. The list of an empty game is a list.
func TestSummarySaysWhetherThePlayersAreKnown(t *testing.T) {
	in := &Instance{state: rcon.StateConnecting}
	step := func(what string, known bool, players int) {
		t.Helper()
		if s := in.Summary(); s.PlayersKnown != known || s.Players != players {
			t.Errorf("%s: known %v with %d players, want %v with %d", what, s.PlayersKnown, s.Players, known, players)
		}
	}
	step("connecting", false, 0)
	in.state = rcon.StateOnline
	step("online, no list yet", false, 0)
	in.players = []Player{}
	step("an empty list", true, 0)
	in.players = []Player{{ID: "1"}}
	step("a player", true, 1)
}

// The same through the poll and a lost connection.
func TestPlayersAreKnownAfterTheFirstListOnly(t *testing.T) {
	e := setup(t, nil)
	eventually(t, "the empty list", func() bool { s := e.in.Summary(); return s.PlayersKnown && s.Players == 0 })
	e.in.onState(rcon.StateConnecting, rcon.Banner{})
	if s := e.in.Summary(); s.PlayersKnown {
		t.Fatal("known without a connection")
	}
}

func TestSummarySaysWhetherThereIsAnUpdateCommand(t *testing.T) {
	for cmd, want := range map[string]bool{"": false, "/opt/update.sh": true} {
		in, err := New(Config{ID: "s1", UpdateCommand: cmd}, Deps{})
		if err != nil {
			t.Fatal(err)
		}
		if d := in.Detail(); d.UpdateCommandSet != want || d.Config.UpdateCommandSet != want {
			t.Errorf("%q: summary %v, config %v", cmd, d.UpdateCommandSet, d.Config.UpdateCommandSet)
		}
	}
}
