// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
)

// Regression tests for review 2 of PR #30 (the proof-of-concept tests of the reviewer, with assertions).

// zedWorld adds a session of Zed on us1 only (the fake game is shared by all servers, so it is inserted) and
// returns its id.
func zedWorld(t *testing.T) (*world, int64) {
	w := newWorld(t)
	return w, w.addSession(t, w.us1, "9", "Zed", "10.9.9.9", "zzzzzz-1111-2222-3333", "uuuuuu-4444-5555")
}

func (w *world) addSession(t *testing.T, server, pid, name, ip, hwid, uuid string) int64 {
	t.Helper()
	id, err := store.InsertID(w.st.DB, `INSERT INTO player_sessions(server_id,player_id,name,ip,hwid,uuid,joined_at,left_at) VALUES(?,?,?,?,?,?,?,?)`,
		server, pid, name, ip, hwid, uuid, "2026-12-19T10:00:00Z", "2026-12-19T11:00:00Z")
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// I-A (a): what HistoryBanDialog sends for a row of us1 with reach "tags eu": the session, never typed values. An
// identifier admin who sees only eu must not read the us1 values; the old typed request lost the sources.
func TestIAHistoryBanKeepsTheSourcesOfTagReach(t *testing.T) {
	t.Parallel()
	w, zsid := zedWorld(t)
	euadm := w.newUser("euadm", rbac.RoleAdmin, tagScope("eu"))
	if r := w.do("GET", "/api/servers/"+w.us1+"/history", nil, nil, euadm); r.Code != 404 {
		t.Fatalf("euadm has no access to us1 history: %d", r.Code)
	}
	r := w.do("POST", "/api/bans", map[string]any{"sessionId": zsid, "identifiers": []string{"hwid", "uuid", "ip"}, "reason": "us cheater",
		"reach": "tags", "tags": []string{"eu"}, "durationMinutes": 10080}, nil, w.admin)
	if r.Code != 201 {
		t.Fatalf("ban by session: %d %s", r.Code, r.Body)
	}
	if l := string(w.do("GET", "/api/bans?active=all", nil, nil, euadm).Body); hasLeak(l) {
		t.Fatalf("euadm reads us1-only values: %s", l)
	}
	if l := string(w.do("GET", "/api/bans?active=all", nil, nil, w.admin).Body); !hasLeak(l) {
		t.Fatalf("the super admin sees the values: %s", l)
	}
}

// I-A (b): an account that bans everywhere but sees identifiers on eu1 only bans from its eu1 history by session.
func TestIAMixedAccountBansFromHistoryBySession(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	c := w.newUser("mixed", rbac.RoleModerator, rbac.AllScope)
	u, _ := w.au.UserOf(c)
	w.rbac.AddBinding(rbac.RoleAdmin, rbac.UserSubject(u.ID), rbac.Scope{Kind: rbac.ScopeServers, Servers: []string{w.eu1}})
	c = w.loginAs("mixed", "a-long-enough-pass")
	if h := string(w.do("GET", "/api/servers/"+w.eu1+"/history", nil, nil, c).Body); !strings.Contains(h, secretHWID) {
		t.Fatal("the eu1 history shows values to this account")
	}
	// the typed request of the old dialog is refused: identifiers are not covered on the whole reach (this is why the UI never sends it)
	if r := w.do("POST", "/api/bans", map[string]any{"name": "Anna", "hwid": secretHWID, "reason": "x", "reach": "all"}, nil, c); r.Code != 403 {
		t.Fatalf("typed values need identifiers on the whole reach: %d", r.Code)
	}
	r := w.do("POST", "/api/bans", map[string]any{"sessionId": w.sessionID(c, w.eu1), "identifiers": []string{"hwid", "uuid"}, "reason": "x", "reach": "all", "durationMinutes": 10080}, nil, c)
	if r.Code != 201 {
		t.Fatalf("the same ban by session: %d %s", r.Code, r.Body)
	}
}

// I-A: aliases go by alias session ids; the server records each alias session's server as a source and checks
// history.view on it.
func TestIAAliasSessionsAreSourcedAndChecked(t *testing.T) {
	t.Parallel()
	w, zsid := zedWorld(t)
	anna := w.sessionID(w.admin, w.eu1)
	euadm := w.newUser("euadm", rbac.RoleAdmin, tagScope("eu"))
	// an account that cannot see us1 history cannot name a us1 session
	if r := w.do("POST", "/api/bans", map[string]any{"sessionId": w.sessionID(euadm, w.eu1), "aliasSessions": []int64{zsid}, "identifiers": []string{"hwid"},
		"reason": "x", "reach": "server", "serverId": w.eu1}, nil, euadm); r.Code != 404 {
		t.Fatalf("alias session on an invisible server: %d %s", r.Code, r.Body)
	}
	// the super admin bans Anna (eu1) with Zed (us1) as an alias on reach eu
	r := w.do("POST", "/api/bans", map[string]any{"sessionId": anna, "aliasSessions": []int64{zsid}, "identifiers": []string{"hwid", "uuid", "ip"},
		"reason": "x", "reach": "tags", "tags": []string{"eu"}}, nil, w.admin)
	if r.Code != 201 {
		t.Fatalf("ban with an alias session: %d %s", r.Code, r.Body)
	}
	rows := w.rawBans(w.admin, "?active=all")
	if len(rows) != 2 {
		t.Fatalf("one ban for the person, one for the alias: %d", len(rows))
	}
	if l := string(w.do("GET", "/api/bans?active=all", nil, nil, euadm).Body); hasLeak(l) {
		t.Fatalf("the alias's us1 values leak to an eu-only identifier admin: %s", l)
	}
	if !strings.Contains(string(w.do("GET", "/api/bans?active=all", nil, nil, euadm).Body), "Anna") {
		t.Fatal("euadm still sees the ban of Anna")
	}
	// alias sessions only with a session; kinds not chosen are not taken from them
	if r := w.do("POST", "/api/bans", map[string]any{"name": "x", "hwid": "h", "aliasSessions": []int64{zsid}, "reason": "x", "reach": "all"}, nil, w.admin); r.Code != 400 {
		t.Fatalf("alias sessions without sessionId: %d", r.Code)
	}
}

// C1 (PoC KeyOracle): typed guesses by a moderator are refused and no row carries keys.
func TestC1TypedGuessesAreRefused(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	for _, body := range []map[string]any{
		{"hwid": "guess-1-2-3", "reason": "x", "reach": "server", "serverId": w.eu1},
		{"HWID": "guess-1-2-3", "reason": "x", "reach": "server", "serverId": w.eu1},
		{"ip": " ", "reason": "x", "reach": "server", "serverId": w.eu1},
	} {
		if r := w.do("POST", "/api/bans", body, nil, w.mod); r.Code != 403 {
			t.Errorf("typed %v: %d %s", body, r.Code, r.Body)
		}
	}
	for _, row := range w.rawBans(w.mod, "?active=all") {
		if _, ok := row["keys"]; ok {
			t.Errorf("keys in a ban row")
		}
	}
}

// C2 (PoC Laundering): session and alias-key bans of a us1-only player leak nothing to an eu1-only identifier admin; q
// matches values only where they are visible.
func TestC2SessionAndAliasBansDoNotLaunderValues(t *testing.T) {
	t.Parallel()
	w, zsid := zedWorld(t)
	u, _ := w.au.UserOf(w.ia)
	w.rbac.AddBinding(rbac.RoleViewer, rbac.UserSubject(u.ID), rbac.AllScope)
	ia := w.loginAs("ida", "a-long-enough-pass")
	r := w.do("POST", "/api/bans", map[string]any{"sessionId": zsid, "identifiers": []string{"hwid", "uuid", "ip"}, "reason": "x", "reach": "server", "serverId": w.eu1, "durationMinutes": 1}, nil, ia)
	if r.Code != 201 || hasLeak(string(r.Body)) {
		t.Fatalf("session ban: %d leak=%v", r.Code, hasLeak(string(r.Body)))
	}
	var hrows []map[string]any
	json.Unmarshal(w.do("GET", "/api/servers/"+w.us1+"/history?q=zed", nil, nil, ia).Body, &hrows)
	keys, _ := hrows[0]["keys"].(map[string]any)
	r = w.do("POST", "/api/bans", map[string]any{"sessionId": w.sessionID(ia, w.eu1), "identifiers": []string{"hwid", "uuid"},
		"aliasKeys": []map[string]any{{"hwid": keys["hwid"], "uuid": keys["uuid"]}}, "reason": "x", "reach": "server", "serverId": w.eu1, "durationMinutes": 1}, nil, ia)
	if r.Code != 201 || hasLeak(string(r.Body)) {
		t.Fatalf("alias ban: %d, leak=%v (the request must succeed, or \"no leak\" proves nothing)", r.Code, hasLeak(string(r.Body)))
	}
	if n := len(w.rawBans(w.admin, "?active=all")); n != 3 {
		t.Fatalf("the session ban, the main ban and the alias ban: %d rows", n)
	}
	if hasLeak(string(w.do("GET", "/api/bans?active=all", nil, nil, ia).Body)) {
		t.Fatal("list leaks")
	}
	for _, q := range []string{"10.9.9", "zzzzzz", "[ip]", "[hwid]"} {
		if n := w.do("GET", "/api/bans?active=all&q="+q, nil, nil, ia).H.Get("X-Total-Count"); q[0] != '[' && n != "0" {
			t.Errorf("q=%s total=%s", q, n)
		}
	}
}

// C2 (PoC DeletedSource): after the source server is deleted its values stay hidden from the creator; ids are not reused.
func TestC2DeletedSourceHidesValuesAndIDsAreNotReused(t *testing.T) {
	t.Parallel()
	w, zsid := zedWorld(t)
	c := w.newUser("two", rbac.RoleAdmin, rbac.Scope{Kind: rbac.ScopeServers, Servers: []string{w.eu1, w.us1}})
	if r := w.do("POST", "/api/bans", map[string]any{"sessionId": zsid, "identifiers": []string{"hwid"}, "reason": "x", "reach": "server", "serverId": w.eu1}, nil, c); r.Code != 201 {
		t.Fatalf("create: %d %s", r.Code, r.Body)
	}
	w.do("DELETE", "/api/servers/"+w.us1, nil, nil, w.admin)
	if hasLeak(string(w.do("GET", "/api/bans?active=all", nil, nil, c).Body)) {
		t.Fatal("the creator sees the values of a deleted source")
	}
	if !hasLeak(string(w.do("GET", "/api/bans?active=all", nil, nil, w.admin).Body)) {
		t.Fatal("the super admin sees them")
	}
	if nid := w.addNamed(w.admin, "US One", []string{"us"}); nid == w.us1 {
		t.Fatalf("server id %s was reused", nid)
	}
}

// C2 live path (PoC LivePath): ban-only on us1 with identifiers on tag eu: a live ban with reach #eu is 201 and hides values.
func TestC2LiveBanWithoutIdentifiersOnTheSourceHidesValues(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.rbac.PutRole(rbac.Role{ID: "banid", Name: "Ban with identifiers", Perms: []rbac.Perm{rbac.ServersView, rbac.HistoryView, rbac.BansView, rbac.PlayersBan, rbac.PlayersViewIdentifiers}})
	w.rbac.PutRole(rbac.Role{ID: "banonly", Name: "Ban only", Perms: []rbac.Perm{rbac.ServersView, rbac.HistoryView, rbac.BansView, rbac.PlayersBan}})
	c := w.newUser("split", "banid", tagScope("eu"))
	u, _ := w.au.UserOf(c)
	w.rbac.AddBinding("banonly", rbac.UserSubject(u.ID), rbac.Scope{Kind: rbac.ScopeServers, Servers: []string{w.us1}})
	c = w.loginAs("split", "a-long-enough-pass")
	r := w.do("POST", "/api/servers/"+w.us1+"/players/5/ban", map[string]any{"playerName": "Anna", "reason": "x", "reach": "tags", "tags": []string{"eu"}, "durationMinutes": 1}, nil, c)
	l := string(w.do("GET", "/api/bans?active=all", nil, nil, c).Body)
	if r.Code != 201 || strings.Contains(string(r.Body), secretHWID) || strings.Contains(l, secretHWID) {
		t.Fatalf("live ban: %d; response leaks=%v; list leaks=%v", r.Code, strings.Contains(string(r.Body), secretHWID), strings.Contains(l, secretHWID))
	}
}

// m1: a rename onto an invisible server's name is answered 400 invalid_server{name}; a free name 200. This is a known
// residual of the design: the test pins it.
func TestM1RenameCollisionIsADocumentedResidual(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	r := w.do("PATCH", "/api/servers/"+w.eu1, map[string]any{"name": "US One"}, nil, w.ia)
	if r.Code != 400 || !strings.Contains(string(r.Body), "invalid_server") {
		t.Fatalf("collision with an invisible server: %d %s", r.Code, r.Body)
	}
	if r := w.do("PATCH", "/api/servers/"+w.eu1, map[string]any{"name": "Nope Free"}, nil, w.ia); r.Code != 200 {
		t.Fatalf("a free name: %d %s", r.Code, r.Body)
	}
}
