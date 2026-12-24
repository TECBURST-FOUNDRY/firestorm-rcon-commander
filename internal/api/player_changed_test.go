// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/gamelog"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
)

func (e *testEnv) countCommands(prefix string) int {
	n := 0
	for _, c := range e.rcon.Commands() {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

// The dialog sends the name it showed. The game gives a player number to somebody else after a leave: the request
// then hits nobody (409 player_changed). A request without a name (an API token) keeps working.
func TestPlayerActionChecksTheNameTheDialogShowed(t *testing.T) {
	t.Parallel()
	e := setup(t)
	c := e.login()
	id := e.addServer(c) // player 5 is Anna
	url := "/api/servers/" + id + "/actions"
	r := e.do("POST", url, map[string]any{"action": "kick", "playerId": "5", "playerName": "Somebody Else"}, nil, c)
	if r.Code != 409 || errCode(r.Body) != "player_changed" {
		t.Fatalf("another name: %d %s", r.Code, r.Body)
	}
	if n := e.countCommands("Kick"); n != 0 {
		t.Fatalf("the kick was sent anyway (%d)", n)
	}
	r = e.do("POST", url, map[string]any{"action": "kick", "playerId": "9", "playerName": "Anna"}, nil, c)
	if r.Code != 409 || errCode(r.Body) != "player_changed" {
		t.Fatalf("a player that is not here: %d %s", r.Code, r.Body)
	}
	if r := e.do("POST", url, map[string]any{"action": "kick", "playerId": "5", "playerName": "anna"}, nil, c); r.Code != 200 {
		t.Fatalf("the right name: %d %s", r.Code, r.Body)
	}
	if r := e.do("POST", url, map[string]any{"action": "kill", "playerId": "5"}, nil, c); r.Code != 200 {
		t.Fatalf("an API client without a name: %d %s", r.Code, r.Body)
	}
	// the join time tells two people of the same name apart
	e.rcon.Emit("PLAYER", "Enter;", "GDI,5,Anna", "from", "10.0.0.5", "hwid", "H5", "UUID", "")
	time.Sleep(50 * time.Millisecond)
	r = e.do("POST", url, map[string]any{"action": "kill", "playerId": "5", "playerName": "Anna", "playerJoinedAt": time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano)}, nil, c)
	if r.Code != 409 || errCode(r.Body) != "player_changed" {
		t.Fatalf("another join time: %d %s", r.Code, r.Body)
	}
}

// The log says at once that the player left; the next list poll may be seconds away. The check reads the log's view.
func TestPlayerActionNoticesALeaveBeforeThePoll(t *testing.T) {
	t.Parallel()
	e := setup(t)
	c := e.login()
	id := e.addServer(c)
	e.rcon.Emit("PLAYER", "Enter;", "GDI,5,Anna", "from", "10.0.0.5", "hwid", "H5", "UUID", "")
	e.rcon.Emit("PLAYER", "Exit;", "GDI,5,Anna")
	e.rcon.Emit("PLAYER", "Enter;", "Nod,5,Eve", "from", "10.0.0.6", "hwid", "H6", "UUID", "")
	time.Sleep(20 * time.Millisecond) // the list still says Anna for a moment, or Eve once the poll has run
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		r := e.do("POST", "/api/servers/"+id+"/actions", map[string]any{"action": "kill", "playerId": "5", "playerName": "Anna"}, nil, c)
		if r.Code == 409 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("a request for Anna still reached player 5, who is Eve now")
}

func TestBanPlayerChecksTheNameTheDialogShowed(t *testing.T) {
	t.Parallel()
	e := setup(t)
	c := e.login()
	id := e.addServer(c)
	url := "/api/servers/" + id + "/players/5/ban"
	r := e.do("POST", url, map[string]any{"reason": "x", "matchIp": true, "playerName": "Somebody Else"}, nil, c)
	if r.Code != 409 || errCode(r.Body) != "player_changed" {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	if n := len(e.get(t, "/api/bans?active=all", c)); n != 0 {
		t.Fatalf("a ban was made for the wrong player: %d", n)
	}
	if r := e.do("POST", url, map[string]any{"reason": "x", "matchIp": true, "playerName": "Anna"}, nil, c); r.Code != 201 {
		t.Fatalf("the right name: %d %s", r.Code, r.Body)
	}
}

// After a restart of the game the same name and number can be another person from another address.
func TestRowBanIgnoresOpenSessionFromAnotherAddress(t *testing.T) {
	t.Parallel()
	e := setup(t)
	c := e.login()
	id := e.addServer(c)
	e.hist.Track(id, gamelog.Event{Kind: gamelog.KindEnter, PlayerID: "5", Name: "Anna", IP: "9.9.9.9", HWID: "HW-OTHER", UUID: "UU-OTHER"}, time.Now().Add(-time.Hour))
	r := e.do("POST", "/api/servers/"+id+"/players/5/ban", map[string]any{"playerName": "Anna", "reason": "x"}, nil, c)
	if r.Code != 400 || errCode(r.Body) != "no_identifier" {
		t.Fatalf("banned with the identifiers of a session from another address: %d %s", r.Code, r.Body)
	}
}

// A ban lasts, so a person at the dialog must say whom she picked: a session request without the name is refused.
// An API token may still send the number alone.
func TestBanPlayerNeedsTheNameFromASessionNotFromAToken(t *testing.T) {
	t.Parallel()
	e := setup(t)
	c := e.login()
	id := e.addServer(c)
	url := "/api/servers/" + id + "/players/5/ban"
	r := e.do("POST", url, map[string]any{"reason": "x", "matchIp": true}, nil, c)
	if r.Code != 400 || errCode(r.Body) != "bad_request" || !strings.Contains(string(r.Body), "playerName") {
		t.Fatalf("a session without the name: %d %s", r.Code, r.Body)
	}
	if n := len(e.get(t, "/api/bans?active=all", c)); n != 0 {
		t.Fatalf("a ban was made: %d", n)
	}
	tk := e.mkToken(c, "bot", bind(rbac.RoleAdmin, rbac.AllScope))
	r = e.do("POST", url, map[string]any{"reason": "x", "matchIp": true}, bearer(tk.Secret), "")
	if r.Code != 201 {
		t.Fatalf("a token with the number alone: %d %s", r.Code, r.Body)
	}
}

// Admin rights in the game: only for the player the dialog named, and the audit log has both steps.
func TestMakeAndRevokeAdmin(t *testing.T) {
	t.Parallel()
	e := setup(t)
	c := e.login()
	id := e.addServer(c) // player 5 is Anna
	url := "/api/servers/" + id + "/actions"
	if r := e.do("POST", url, map[string]any{"action": "makeadmin", "playerId": "5"}, nil, c); r.Code != 400 || errCode(r.Body) != "bad_request" {
		t.Fatalf("without a name: %d %s", r.Code, r.Body)
	}
	if r := e.do("POST", url, map[string]any{"action": "makeadmin", "playerId": "5", "playerName": "Somebody Else"}, nil, c); r.Code != 409 {
		t.Fatalf("another name: %d %s", r.Code, r.Body)
	}
	if n := e.countCommands("MakeAdmin"); n != 0 {
		t.Fatalf("sent anyway (%d)", n)
	}
	for action, want := range map[string]string{"makeadmin": "MakeAdmin pid5", "revokeadmin": "ForceKick pid5 Your admin rights were removed"} {
		if r := e.do("POST", url, map[string]any{"action": action, "playerId": "5", "playerName": "Anna"}, nil, c); r.Code != 200 {
			t.Fatalf("%s: %d %s", action, r.Code, r.Body)
		}
		if !slices.Contains(e.rcon.Commands(), want) {
			t.Fatalf("%s: %v", want, e.rcon.Commands())
		}
		var rows []struct{ Target, Detail string }
		r := e.do("GET", "/api/audit?limit=50", nil, nil, c)
		if err := json.Unmarshal(r.Body, &rows); err != nil || !slices.ContainsFunc(rows, func(a struct{ Target, Detail string }) bool {
			return a.Target == action && strings.HasPrefix(a.Detail, "5 Anna")
		}) {
			t.Fatalf("%s with the player's name is not in the audit log: %v %s", action, err, r.Body)
		}
	}
}

// A ban counts as enforced only when the game removed the player.
func TestABanTheGameRefusesIsNoHit(t *testing.T) {
	for _, answer := range []string{"", "Error: Failed to kick"} {
		e := setup(t)
		c := e.login()
		id := e.addServer(c)
		base := e.rcon.CurrentHandler()
		e.rcon.SetHandler(func(cmd string) ([][]string, string) {
			if strings.HasPrefix(cmd, "ForceKick ") && answer != "" {
				return [][]string{{answer}}, ""
			}
			return base(cmd)
		})
		r := e.do("POST", "/api/servers/"+id+"/players/5/ban", map[string]any{"playerName": "Anna", "reason": "r", "matchIp": true}, nil, c)
		var b struct{ Hits int }
		if err := json.Unmarshal(r.Body, &b); err != nil || r.Code != 201 || (b.Hits == 1) != (answer == "") {
			t.Fatalf("%q: %d hits %d %v", answer, r.Code, b.Hits, err)
		}
	}
}

func TestRefusedByTheGame(t *testing.T) {
	for out, want := range map[string]bool{"Error: Player already admin": true, " error: x": true, "Set player as admin": false, "": false, "No Error: here": false} {
		if refused(out) != want {
			t.Errorf("refused(%q) = %v", out, !want)
		}
	}
}
