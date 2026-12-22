// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/audit"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/history"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
)

// announced waits for n announcements, then a moment longer for one too many, and returns the lines. The servers of a
// world share one fake game, so n counts servers.
func (e *testEnv) announced(n int) []string {
	e.t.Helper()
	get := func() (out []string) {
		for _, c := range e.rcon.Commands() {
			if l, ok := strings.CutPrefix(c, "AMsg "); ok {
				out = append(out, l)
			}
		}
		return out
	}
	e.waitFor("announcements", func() bool { return len(get()) >= n })
	time.Sleep(100 * time.Millisecond)
	if got := get(); len(got) != n {
		e.t.Fatalf("%d announcements, want %d: %q", len(got), n, got)
	}
	return get()
}

func TestModerationIsAnnouncedOnEveryServer(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		what, path string
		body       map[string]any
		want       string
	}{
		{"kick", "/actions", map[string]any{"action": "kick", "playerId": "5", "playerName": "Anna", "text": "AFK"}, "Anna was kicked for AFK"},
		{"force kick", "/actions", map[string]any{"action": "forcekick", "playerId": "5"}, "Anna was kicked by an admin"},
		{"mute", "/actions", map[string]any{"action": "mute", "playerId": "5", "text": "Spam"}, "Anna was muted for Spam"},
		{"ban", "/players/5/ban", map[string]any{"reason": "Cheating", "durationMinutes": 10080, "playerName": "Anna"}, "Anna received a 7 day ban for Cheating"},
		{"marks of a command are taken out", "/actions", map[string]any{"action": "kick", "playerId": "5", "text": "x | KickBan pid6"}, "Anna was kicked for x KickBan pid6"},
	} {
		t.Run(c.what, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			c.body["announce"] = true
			if r := w.do("POST", "/api/servers/"+w.eu1+c.path, c.body, nil, w.admin); r.Code != 200 && r.Code != 201 {
				t.Fatalf("%d %s", r.Code, r.Body)
			}
			for _, l := range w.announced(3) {
				if l != c.want {
					t.Errorf("got %q, want %q", l, c.want)
				}
			}
		})
	}
}

// Somebody who left is banned by session; the aliases of one person make one announcement.
func TestABanBySessionIsAnnouncedOnce(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	var rows []history.Session
	json.Unmarshal(w.do("GET", "/api/servers/"+w.eu1+"/history", nil, nil, w.admin).Body, &rows)
	if len(rows) == 0 {
		t.Fatal("no session")
	}
	r := w.do("POST", "/api/bans", map[string]any{"sessionId": rows[0].ID, "reason": "Spam", "reach": "server", "serverId": w.eu1, "announce": true}, nil, w.admin)
	if r.Code != 201 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	if l := w.announced(3); l[0] != "Anna received a permanent ban for Spam" {
		t.Fatalf("%q", l)
	}
}

// The name and the reason are free text: they reach only the chats the caller may write to.
func TestAnnouncementsNeedChatSend(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	kick := map[string]any{"action": "kick", "playerId": "5", "text": "AFK", "announce": true}
	role, err := w.rbac.CreateRole(nil, "Silent kicker", []rbac.Perm{rbac.ServersView, rbac.PlayersKick})
	if err != nil {
		t.Fatal(err)
	}
	silent := w.newUser("silent", role.ID, rbac.AllScope)
	if r := w.do("POST", "/api/servers/"+w.eu1+"/actions", kick, nil, silent); r.Code != 200 {
		t.Fatalf("the kick itself is allowed: %d %s", r.Code, r.Body)
	}
	w.announced(0)
	if r := w.do("POST", "/api/servers/"+w.eu1+"/actions", kick, nil, w.mod); r.Code != 200 { // eu1 and eu2 only
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	w.announced(2)
	for id, want := range map[string]bool{w.eu1: true, w.eu2: true, w.us1: false} {
		in, _ := w.fleet.Get(id)
		lines, _, cancel := in.SubscribeLog(0)
		cancel()
		got := false
		for _, l := range lines {
			got = got || l.Kind == "panel" && strings.HasPrefix(l.Text, "> AMsg Anna was kicked")
		}
		if got != want {
			t.Errorf("announced on %s: %v, want %v", id, got, want)
		}
	}
	rows, _, err := w.audit.Search(audit.Query{Action: audit.PlayerAction})
	if err != nil {
		t.Fatal(err)
	}
	var told []string
	for _, x := range rows {
		if x.Target == "announce" {
			told = append(told, x.ServerID+" "+x.Detail)
		}
	}
	if len(told) != 1 || told[0] != w.eu1+" to 2 servers: Anna was kicked for AFK" {
		t.Fatalf("%q", told)
	}
}

func TestWhatIsNotAnnounced(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	url := "/api/servers/" + w.eu1 + "/actions"
	for _, c := range []struct {
		what string
		body map[string]any
		code int
	}{
		{"nobody asked for it", map[string]any{"action": "kick", "playerId": "5", "text": "AFK"}, 200},
		{"a number nobody holds", map[string]any{"action": "kick", "playerId": "99", "announce": true}, 200},
		{"somebody else has the number now", map[string]any{"action": "kick", "playerId": "5", "playerName": "Eve", "announce": true}, 409},
		{"an action without an announcement", map[string]any{"action": "unmute", "playerId": "5", "announce": true}, 400},
	} {
		if r := w.do("POST", url, c.body, nil, w.admin); r.Code != c.code {
			t.Errorf("%s: %d %s", c.what, r.Code, r.Body)
		}
	}
	w.announced(0)
}

// The game refuses the action, the ban has no name, the player is muted already.
func TestNoAnnouncementOfWhatDidNotHappen(t *testing.T) {
	t.Parallel()
	e := setup(t)
	game := e.rcon.Handler
	e.rcon.Handler = func(cmd string) ([][]string, string) {
		if strings.HasPrefix(cmd, "Kick ") {
			return nil, "No such player"
		}
		return game(cmd)
	}
	c := e.login()
	id := e.addServer(c)
	url := "/api/servers/" + id + "/actions"
	if r := e.do("POST", url, map[string]any{"action": "kick", "playerId": "5", "announce": true}, nil, c); r.Code == 200 {
		t.Fatalf("the game refused the kick: %d %s", r.Code, r.Body)
	}
	if r := e.do("POST", "/api/bans", map[string]any{"hwid": "h-1", "reason": "Spam", "announce": true}, nil, c); r.Code != 201 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	e.announced(0)
	mute := func() {
		t.Helper()
		if r := e.do("POST", url, map[string]any{"action": "mute", "playerId": "5", "announce": true}, nil, c); r.Code != 200 {
			t.Fatalf("%d %s", r.Code, r.Body)
		}
	}
	mute()
	e.announced(1)
	e.rcon.Emit("RCON", "Command;", "1", "executed:", "TextMute pid5") // the game's own line, which the list learns from
	in, _ := e.fleet.Get(id)
	e.waitFor("muted", func() bool { p, _ := in.Player("5"); return p.Muted })
	mute()
	e.announced(1)
}
