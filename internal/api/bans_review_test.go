// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/bans"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/privacy"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
)

// Regression tests for the review of PR #30 (findings C1, C2, I1, M1, M2, M3, M12).

// rawBans lists /api/bans as generic maps so a test sees every field that is sent.
func (w *world) rawBans(c, query string) []map[string]any {
	w.t.Helper()
	r := w.do("GET", "/api/bans"+query, nil, nil, c)
	if r.Code != 200 {
		w.t.Fatalf("GET /api/bans%s: %d %s", query, r.Code, r.Body)
	}
	var l []map[string]any
	json.Unmarshal(r.Body, &l)
	return l
}

// C1: raw identifier fields of POST /api/bans need players.view_identifiers on the whole reach.
func TestC1TypedValueBanNeedsIdentifiersOnTheReach(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	for _, field := range []string{"hwid", "steamId", "uuid", "ip"} {
		r := w.do("POST", "/api/bans", map[string]any{field: "guess-1-2-3", "reason": "x", "reach": "server", "serverId": w.eu1, "durationMinutes": 1}, nil, w.mod)
		if r.Code != 403 {
			t.Fatalf("moderator typed %s: %d %s", field, r.Code, r.Body)
		}
	}
	// the same with a session id next to the typed value
	sid := w.sessionID(w.mod, w.eu1)
	if r := w.do("POST", "/api/bans", map[string]any{"sessionId": sid, "identifiers": []string{"hwid"}, "hwid": "x-1-2-3", "reason": "x", "reach": "server", "serverId": w.eu1}, nil, w.mod); r.Code != 403 {
		t.Fatalf("typed value next to a session: %d", r.Code)
	}
	// the principal with the permission on only part of the reach is refused too
	if r := w.do("POST", "/api/bans", map[string]any{"hwid": "guess-1-2-3", "reason": "x", "reach": "tags", "tags": []string{"eu"}}, nil, w.ia); r.Code != 403 {
		t.Fatalf("identifiers on eu1 only, reach is tag eu: %d", r.Code)
	}
	// create, then list, then compare keys: a wrong and a right guess look the same to everyone
	for _, c := range map[string]string{"ida": w.ia, "mod": w.mod, "viewer": w.viewer} {
		for _, guess := range []string{"wrong-guess-1-2", secretHWID} {
			r := w.do("POST", "/api/bans", map[string]any{"hwid": guess, "reason": "x", "reach": "server", "serverId": w.eu1, "durationMinutes": 1}, nil, w.ia)
			if r.Code != 201 {
				t.Fatalf("identifier admin on its server: %d %s", r.Code, r.Body)
			}
			for _, row := range w.rawBans(c, "?active=all") {
				if _, has := row["keys"]; has {
					t.Fatalf("a ban row carries keys: %v", row)
				}
			}
		}
	}
}

func hasLeak(s string) bool {
	return strings.Contains(s, "10.9.9.9") || strings.Contains(s, "zzzzzz-1111") || strings.Contains(s, "uuuuuu-4444")
}

// C2: values of a ban are shown only with players.view_identifiers on the reach and on the servers they came from.
func TestC2BanValuesFollowTheirSourceServers(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.joinPlayer("Zed", "9", "10.9.9.9", "zzzzzz-1111-2222-3333", "uuuuuu-4444-5555")
	w.waitFor("zed", func() bool { _, n, _ := w.hist.Search(w.us1, "zed", 10, 0); return n >= 1 })
	u, _ := w.au.UserOf(w.ia)
	w.rbac.AddBinding(rbac.RoleViewer, rbac.UserSubject(u.ID), rbac.AllScope)
	ia := w.loginAs("ida", "a-long-enough-pass")
	var rows []struct {
		ID int64 `json:"id"`
	}
	json.Unmarshal(w.do("GET", "/api/servers/"+w.us1+"/history?q=zed", nil, nil, ia).Body, &rows)
	if len(rows) == 0 {
		t.Fatal("no us1 session")
	}
	r := w.do("POST", "/api/bans", map[string]any{"sessionId": rows[0].ID, "identifiers": []string{"hwid", "uuid", "ip"}, "reason": "x", "reach": "server", "serverId": w.eu1, "durationMinutes": 1}, nil, ia)
	if r.Code != 201 {
		t.Fatalf("create: %d %s", r.Code, r.Body)
	}
	if hasLeak(string(r.Body)) {
		t.Errorf("create response shows values from us1: %s", r.Body)
	}
	if body := w.do("GET", "/api/bans?active=all", nil, nil, ia).Body; hasLeak(string(body)) {
		t.Errorf("GET /api/bans shows values from us1: %s", body)
	}
	if r := w.do("GET", "/api/bans?q=10.9.9", nil, nil, ia); strings.Contains(string(r.Body), `"Zed"`) {
		t.Errorf("q matches values of a server without identifiers: %s", r.Body)
	}
	// the admin (all servers) sees them
	if body := w.do("GET", "/api/bans?active=all", nil, nil, w.admin).Body; !strings.Contains(string(body), "10.9.9.9") {
		t.Errorf("super admin sees no values: %s", body)
	}
	if body := w.do("GET", "/api/bans?q=10.9.9", nil, nil, w.admin).Body; !strings.Contains(string(body), "Zed") {
		t.Errorf("super admin finds no ban by value: %s", body)
	}
}

func TestC2LivePlayerOnAnotherServerThanTheReach(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.rbac.PutRole(rbac.Role{ID: "banid", Name: "Ban with identifiers", Perms: []rbac.Perm{rbac.ServersView, rbac.HistoryView, rbac.BansView, rbac.PlayersBan, rbac.PlayersViewIdentifiers}})
	w.rbac.PutRole(rbac.Role{ID: "banonly", Name: "Ban only", Perms: []rbac.Perm{rbac.ServersView, rbac.HistoryView, rbac.BansView, rbac.PlayersBan}})
	c := w.newUser("split", "banid", tagScope("eu"))
	u, _ := w.au.UserOf(c)
	w.rbac.AddBinding("banonly", rbac.UserSubject(u.ID), rbac.Scope{Kind: rbac.ScopeServers, Servers: []string{w.us1}})
	c = w.loginAs("split", "a-long-enough-pass")
	// ban the player that is live on us1 for the servers of tag eu
	r := w.do("POST", "/api/servers/"+w.us1+"/players/5/ban", map[string]any{"playerName": "Anna", "reason": "x", "reach": "tags", "tags": []string{"eu"}, "durationMinutes": 1}, nil, c)
	if r.Code != 403 && r.Code != 201 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	noSecrets(t, "ban response", string(r.Body))
	noSecrets(t, "ban list", string(w.do("GET", "/api/bans?active=all", nil, nil, c).Body))
}

func TestC2MigratedBansWithUnknownSourcesNeedTheAllServersGrant(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	sid := w.sessionID(w.ia, w.eu1)
	if r := w.do("POST", "/api/bans", map[string]any{"sessionId": sid, "identifiers": []string{"hwid"}, "reason": "x", "reach": "server", "serverId": w.eu1}, nil, w.ia); r.Code != 201 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	if !strings.Contains(string(w.do("GET", "/api/bans", nil, nil, w.ia).Body), secretHWID) {
		t.Fatal("identifier admin sees its own ban from its own server")
	}
	if _, err := w.st.DB.Exec(`UPDATE bans SET sources=NULL`); err != nil { // a ban from before the sources existed
		t.Fatal(err)
	}
	if err := w.bans.Reload(); err != nil {
		t.Fatal(err)
	}
	if body := w.do("GET", "/api/bans", nil, nil, w.ia).Body; strings.Contains(string(body), secretHWID) {
		t.Errorf("unknown sources: a scoped identifier admin sees values: %s", body)
	}
	if body := w.do("GET", "/api/bans", nil, nil, w.admin).Body; !strings.Contains(string(body), secretHWID) {
		t.Errorf("unknown sources: the all-servers admin sees nothing: %s", body)
	}
}

// I1: every tag of a reach must cover a server now, and all of that tag's servers must be in the actor's scope.
func TestI1EveryTagOfTheReachIsChecked(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	sid := w.sessionID(w.mod, w.eu1)
	for name, tags := range map[string][]string{"empty tag next to a good one": {"eu", "na"}, "unknown tag": {"nowhere"}, "outside tag next to a good one": {"eu", "us"}} {
		r := w.do("POST", "/api/bans", map[string]any{"sessionId": sid, "identifiers": []string{"hwid"}, "reason": "x", "reach": "tags", "tags": tags}, nil, w.mod)
		if r.Code != 403 {
			t.Errorf("%s: %d %s", name, r.Code, r.Body)
		}
	}
	// the all-servers admin gets a 400 for a tag nobody carries (it can see every server, nothing to hide)
	if r := w.do("POST", "/api/bans", map[string]any{"name": "x", "hwid": "h-1-2-3", "reason": "x", "reach": "tags", "tags": []string{"nowhere"}}, nil, w.admin); r.Code != 400 {
		t.Errorf("admin, unknown tag: %d %s", r.Code, r.Body)
	}
	// lifting: a ban whose reach names a tag without servers needs the all-servers grant
	w.rbac.PutRole(rbac.Role{ID: "modplus", Name: "Moderator+", Perms: append(rbac.Templates()[1].Perms, rbac.BansLift)})
	ml := w.newUser("mlp", "modplus", tagScope("eu"))
	b, err := w.bans.Create(bans.Input{Name: "x", Identity: bans.Identity{HWID: "h-1-2-3"}, Reach: bans.ReachTags, Tags: []string{"eu", "na"}, Reason: "r"})
	if err != nil {
		t.Fatal(err)
	}
	if r := w.do("DELETE", "/api/bans/"+itoa(b.ID), nil, nil, ml); r.Code != 403 {
		t.Errorf("lift of a reach with an empty tag: %d", r.Code)
	}
	for _, row := range w.rawBans(ml, "") {
		if row["canLift"] == true {
			t.Errorf("canLift for a reach with an empty tag: %v", row)
		}
	}
}

// M1: free text of a ban is redacted for principals without the permission, and q matches the redacted text.
func TestM1BanReasonIsRedacted(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.do("POST", "/api/bans", map[string]any{"name": "Anna", "hwid": secretHWID, "reason": "alt of 10.0.0.5", "reach": "tags", "tags": []string{"eu"}}, nil, w.admin)
	for name, c := range map[string]string{"mod": w.mod, "viewer": w.viewer} {
		r := w.do("GET", "/api/bans", nil, nil, c)
		noSecrets(t, name, string(r.Body))
		if !strings.Contains(string(r.Body), "[ip]") {
			t.Errorf("%s: the reason is not redacted: %s", name, r.Body)
		}
		if r := w.do("GET", "/api/bans?q=10.0.0", nil, nil, c); strings.Contains(string(r.Body), "Anna") {
			t.Errorf("%s: q matches the unredacted reason: %s", name, r.Body)
		}
	}
	if r := w.do("GET", "/api/bans", nil, nil, w.admin); !strings.Contains(string(r.Body), "alt of 10.0.0.5") {
		t.Errorf("admin sees the raw reason: %s", r.Body)
	}
}

// M2: lists show only servers with servers.view.
func TestM2ListsNeedServersView(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.do("POST", "/api/bans", map[string]any{"name": "Cheat", "hwid": "zzz-1-2-3", "reason": "cheating", "reach": "server", "serverId": w.eu1}, nil, w.admin)
	w.rbac.PutRole(rbac.Role{ID: "blind", Name: "Blind", Perms: []rbac.Perm{rbac.HistoryView, rbac.BansView}})
	c := w.newUser("blind", "blind", rbac.AllScope)
	if r := w.do("GET", "/api/bans", nil, nil, c); strings.Contains(string(r.Body), "Cheat") {
		t.Errorf("bans of servers without servers.view: %s", r.Body)
	}
	if r := w.do("GET", "/api/history", nil, nil, c); strings.Contains(string(r.Body), "Anna") {
		t.Errorf("history of servers without servers.view: %s", r.Body)
	}
}

// M3: alias keys are capped.
func TestM3AliasKeysAreCapped(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	sid := w.sessionID(w.mod, w.eu1)
	var keys []map[string]string
	for i := 0; i < 21; i++ {
		keys = append(keys, map[string]string{"hwid": w.keys.Key(privacy.KindHWID, secretHWID)}) // resolves, so only the cap can refuse it
	}
	r := w.do("POST", "/api/bans", map[string]any{"sessionId": sid, "identifiers": []string{"hwid"}, "reason": "x", "reach": "server", "serverId": w.eu1, "aliasKeys": keys}, nil, w.mod)
	if r.Code != 400 || !strings.Contains(string(r.Body), "aliasKeys") {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
}

// M12: a server or tag outside the scope answers like one that does not exist.
func TestM12ReachErrorsAreNeutral(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	sid := w.sessionID(w.mod, w.eu1)
	var seen []string
	for _, b := range []map[string]any{
		{"reach": "server", "serverId": w.us1}, {"reach": "server", "serverId": "no-such-server"},
		{"reach": "tags", "tags": []string{"us"}}, {"reach": "tags", "tags": []string{"no-such-tag"}},
	} {
		b["sessionId"], b["identifiers"], b["reason"] = sid, []string{"hwid"}, "x"
		r := w.do("POST", "/api/bans", b, nil, w.mod)
		seen = append(seen, itoa(int64(r.Code))+" "+string(r.Body))
		if r.Code != 403 || errCode(r.Body) != "forbidden" || !strings.Contains(string(r.Body), `"reach"`) {
			t.Errorf("%v: %d %s", b, r.Code, r.Body)
		}
	}
	if seen[0] != seen[1] || seen[2] != seen[3] {
		t.Errorf("the answer tells whether the server or tag exists: %q", seen)
	}
}

// C1 (UI): /api/auth/me says where an account may type identifier values, so the Bans form can hide the fields elsewhere.
func TestC1MeSaysWhereValuesMayBeTyped(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	me := func(c string) meBody {
		var m meBody
		json.Unmarshal(w.do("GET", "/api/auth/me", nil, nil, c).Body, &m)
		return m
	}
	if m := me(w.mod); m.Ban.Typed.All || len(m.Ban.Typed.Tags) != 0 {
		t.Errorf("moderator: %+v", m.Ban)
	}
	if m := me(w.admin); !m.Ban.Typed.All || len(m.Ban.Typed.Tags) != 2 {
		t.Errorf("super admin: %+v", m.Ban)
	}
	// identifiers on eu1 only: tag eu also covers eu2, so no tag and no all
	if m := me(w.ia); m.Ban.Typed.All || len(m.Ban.Typed.Tags) != 0 || !contains(m.Servers[w.eu1], "players.view_identifiers") {
		t.Errorf("scoped admin: %+v", m.Ban)
	}
}

// Review 2, F1: the reason is cut at a character boundary; a long reason in Cyrillic or Japanese must stay valid
// UTF-8 (PostgreSQL refuses anything else).
func TestReasonIsCutAtACharacterBoundary(t *testing.T) {
	for _, r := range []string{strings.Repeat("я", 150), strings.Repeat("管", 100), "a" + strings.Repeat("я", 150)} {
		got := cleanReason(r)
		if !utf8.ValidString(got) {
			t.Errorf("%d bytes cut to invalid UTF-8", len(r))
		}
		if len(got) > 200 || len(got) < 198 {
			t.Errorf("cut to %d bytes", len(got))
		}
	}
	if got := cleanReason("short"); got != "short" {
		t.Errorf("short reason changed: %q", got)
	}
}

// A ban by history session, or by another session of the same person, needs history.view on the server of that
// session: without it the number of a session would be a way to act on, and to learn about, somebody else's history.
func TestBanBySessionNeedsTheHistoryOfItsServer(t *testing.T) {
	t.Parallel()
	w, zed := zedWorld(t)
	w.rbac.PutRole(rbac.Role{ID: "banner", Name: "Banner", Perms: []rbac.Perm{rbac.ServersView, rbac.BansView, rbac.PlayersBan}})
	w.rbac.PutRole(rbac.Role{ID: "reader", Name: "Reader", Perms: []rbac.Perm{rbac.HistoryView}})
	c := w.newUser("nohistory", "banner", rbac.AllScope)
	own := w.addSession(t, w.eu1, "8", "Yan", "10.8.8.8", "yyyyyy-1111-2222-3333", "vvvvvv-4444-5555")
	ban := func(session int64, aliases ...int64) resp {
		return w.do("POST", "/api/bans", m{"sessionId": session, "aliasSessions": aliases, "identifiers": []string{"hwid"}, "reason": "x",
			"reach": "server", "serverId": w.eu1}, nil, c)
	}
	if r := ban(zed); r.Code != 404 || errCode(r.Body) != "invalid_player" {
		t.Errorf("a session of a server without history.view: %d %s", r.Code, r.Body)
	}
	// with the history of eu1 only: its session works, the one of us1 does not, not as an alias either
	if _, err := w.rbac.AddBinding("reader", rbac.UserSubject(w.userID("nohistory")), rbac.Scope{Kind: rbac.ScopeServers, Servers: []string{w.eu1}}); err != nil {
		t.Fatal(err)
	}
	c = w.loginAs("nohistory", "a-long-enough-pass")
	if r := ban(own, zed); r.Code != 404 || errCode(r.Body) != "invalid_player" {
		t.Errorf("an alias session of a server without history.view: %d %s", r.Code, r.Body)
	}
	if n := len(w.bans.List(bans.Filter{})); n != 0 {
		t.Errorf("%d ban(s) were made", n)
	}
	if r := ban(own); r.Code != 201 {
		t.Errorf("a session of a server with history.view: %d %s", r.Code, r.Body)
	}
}
