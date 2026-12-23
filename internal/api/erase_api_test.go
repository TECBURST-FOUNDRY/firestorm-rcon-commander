// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/auth"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/erase"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
)

func (e *testEnv) withErase() {
	e.srv.d.Erase = erase.New(erase.Options{DB: e.st, Keyer: e.keys, ForgetLines: e.fleet.ForgetLines, BansDeleted: e.bans.Forget})
}

func (e *testEnv) eraseSession(server, player, name, uuid, steam string, left *time.Time) int64 {
	e.t.Helper()
	var l any
	if left != nil {
		l = store.Time(*left)
	}
	id, err := store.InsertID(e.st.DB, `INSERT INTO player_sessions(server_id,player_id,name,team,ip,hwid,uuid,steam_id,joined_at,left_at) VALUES(?,?,?,?,?,?,?,?,?,?)`,
		server, player, name, "GDI", "203.0.113.9", "", uuid, steam, store.Time(time.Now().Add(-3*time.Hour)), l)
	if err != nil {
		e.t.Fatal(err)
	}
	return id
}

func TestEraseRoutesAreForSuperAdminOnly(t *testing.T) {
	t.Parallel()
	e := setup(t)
	e.withErase()
	admin := e.newUser("adm", rbac.RoleAdmin, rbac.AllScope)
	mod := e.newUser("mod", rbac.RoleModerator, rbac.AllScope)
	for _, c := range []string{admin, mod} {
		e.expect(e.do("POST", "/api/players/erase/preview", map[string]any{"sessionId": 1}, nil, c), 403, "forbidden")
		e.expect(e.do("POST", "/api/players/erase", map[string]any{"sessionId": 1, "token": "x"}, nil, c), 403, "forbidden")
	}
	e.expect(e.do("POST", "/api/players/erase/preview", map[string]any{"sessionId": 1}, nil, ""), 401, "")
	// a custom role can hold it, but a token never can
	if !rbac.TokenForbidden(rbac.Role{ID: "x", Perms: []rbac.Perm{rbac.PlayersErase}}) {
		t.Fatal("a role with players.erase can be bound to a token")
	}
}

func TestPreviewAndEraseOverHTTP(t *testing.T) {
	t.Parallel()
	e := setup(t)
	e.withErase()
	c := e.login()
	left := time.Now().Add(-2 * time.Hour)
	const uuid, steam = "uuid-erase-1", "0x0110000100000042"
	a := e.eraseSession("s1", "3", "Quinn", uuid, steam, &left)
	e.eraseSession("s1", "4", "Quinn", "uuid-other", "", &left) // same name, another person
	e.auditSeed("s1", "makeadmin", "3 Quinn; ok")

	pv := jm(t, e.expect(e.do("POST", "/api/players/erase/preview", map[string]any{"kind": "steamId", "value": "[U:1:66]"}, nil, c), 200, ""))
	ids := pv["identities"].([]any)
	if len(ids) != 2 || pv["online"] != false || pv["token"] == "" {
		t.Fatalf("%v", pv)
	}
	first := ids[0].(map[string]any)
	if first["selected"] != true || first["visits"].(float64) != 1 || first["names"].([]any)[0] != "Quinn" {
		t.Fatalf("%v", first)
	}
	counts := pv["counts"].(map[string]any)
	if counts["sessions"].(float64) != 1 {
		t.Fatalf("%v", counts)
	}
	// the preview opened identifiers: one row
	if n := e.count(`SELECT COUNT(*) FROM audit WHERE action='identifiers.open' AND target='players.erase'`); n != 1 {
		t.Fatalf("%d identifiers.open rows", n)
	}
	token := pv["token"].(string)
	picks := []map[string]string{{"kind": "uuid", "value": uuid}, {"kind": "steamId", "value": steam}}
	body := map[string]any{"kind": "steamId", "value": "[U:1:66]", "picks": picks, "bans": true, "token": token}

	// errors first: a stale token, a pick that is not listed, a malformed start
	e.expect(e.do("POST", "/api/players/erase", map[string]any{"kind": "steamId", "value": "[U:1:66]", "picks": picks, "token": "0"}, nil, c), 409, "changed")
	r := e.expect(e.do("POST", "/api/players/erase", map[string]any{"kind": "steamId", "value": "[U:1:66]", "picks": []map[string]string{{"kind": "uuid", "value": "uuid-other"}}, "token": token}, nil, c), 400, "bad_request")
	if !strings.Contains(string(r.Body), `"field":"picks"`) {
		t.Fatalf("%s", r.Body)
	}
	e.expect(e.do("POST", "/api/players/erase", map[string]any{"token": token}, nil, c), 400, "bad_request")
	e.expect(e.do("POST", "/api/players/erase", map[string]any{"sessionId": 1, "kind": "uuid", "value": "x", "token": token}, nil, c), 400, "bad_request")
	e.expect(e.do("POST", "/api/players/erase", map[string]any{"kind": "name", "value": "Quinn", "token": token}, nil, c), 400, "bad_request")
	e.expect(e.do("POST", "/api/players/erase", map[string]any{"kind": "uuid", "value": "x"}, nil, c), 400, "bad_request") // no token
	e.expect(e.do("POST", "/api/players/erase/preview", map[string]any{"sessionId": 999999}, nil, c), 404, "not_found")
	e.expect(e.do("POST", "/api/players/erase/preview", map[string]any{"kind": "steamId", "value": "Quinn"}, nil, c), 400, "bad_request")
	if e.count(`SELECT COUNT(*) FROM player_sessions`) != 2 {
		t.Fatal("an error removed something")
	}

	res := jm(t, e.expect(e.do("POST", "/api/players/erase", body, nil, c), 200, ""))
	if res["sessions"].(float64) != 1 || res["audit"].(float64) != 1 || res["deletions"].(float64) != 0 {
		t.Fatalf("%v", res)
	}
	if e.exists("player_sessions", a) || e.count(`SELECT COUNT(*) FROM player_sessions`) != 1 {
		t.Fatal("the wrong rows went")
	}
	// the audit row of the erase has counts, no name, no identifier; the other row keeps its place, the name is gone
	var detail, target string
	if err := e.st.DB.QueryRow(`SELECT target, detail FROM audit WHERE action='player.erase'`).Scan(&target, &detail); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"Quinn", uuid, steam, "203.0.113.9"} {
		if strings.Contains(detail+target, bad) {
			t.Fatalf("the audit row holds %q: %s", bad, detail)
		}
	}
	if detail != "sessions=1 logLines=0 checks=0 bans=0 audit=1 deletions=0" {
		t.Fatal(detail)
	}
	var seeded string
	e.st.DB.QueryRow(`SELECT detail FROM audit WHERE action='player.action'`).Scan(&seeded)
	if seeded != "3 [removed]; ok" {
		t.Fatal(seeded)
	}
}

func (e *testEnv) auditSeed(server, target, detail string) {
	e.t.Helper()
	if _, err := e.st.DB.Exec(`INSERT INTO audit(ts,actor_id,actor,server_id,action,target,detail) VALUES(?,?,?,?,?,?,?)`,
		store.Time(time.Now().Add(-150*time.Minute)), "u", "someone", server, "player.action", target, detail); err != nil {
		e.t.Fatal(err)
	}
}

func (e *testEnv) count(q string, args ...any) int {
	e.t.Helper()
	var n int
	if err := e.st.DB.QueryRow(q, args...).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func (e *testEnv) exists(table string, id int64) bool {
	return e.count(`SELECT COUNT(*) FROM `+table+` WHERE id=?`, id) == 1
}

func TestEraseNeedsAFreshLoginAndAnOfflinePlayer(t *testing.T) {
	t.Parallel()
	e := setup(t)
	e.withErase()
	clock := e.skewClock()
	c := e.login()
	id := e.eraseSession("s1", "3", "Quinn", "uuid-e2", "", nil) // still open
	pv := jm(t, e.expect(e.do("POST", "/api/players/erase/preview", map[string]any{"sessionId": id}, nil, c), 200, ""))
	if pv["online"] != true {
		t.Fatalf("%v", pv)
	}
	body := map[string]any{"sessionId": id, "picks": []map[string]string{{"kind": "uuid", "value": "uuid-e2"}}, "token": pv["token"]}
	e.expect(e.do("POST", "/api/players/erase", body, nil, c), 409, "player_online")
	clock.add(auth.FreshTTL + time.Minute)
	// the preview needs no fresh login; the removal does
	e.expect(e.do("POST", "/api/players/erase/preview", map[string]any{"sessionId": id}, nil, c), 200, "")
	e.expect(e.do("POST", "/api/players/erase", body, nil, c), 428, "reauth_required")
	if e.count(`SELECT COUNT(*) FROM audit WHERE action='player.erase'`) != 0 {
		t.Fatal("an audit row of an erase that did not happen")
	}
}

// Events that are not written in time: nothing was looked at, nothing changed, and the answer says to try again.
func TestEraseAnswers503WhenTheQueuedEventsAreNotWritten(t *testing.T) {
	t.Parallel()
	e := setup(t)
	e.srv.d.Erase = erase.New(erase.Options{DB: e.st, Keyer: e.keys,
		Settle: func(ctx context.Context) error { return context.DeadlineExceeded }})
	c := e.login()
	id := e.eraseSession("s1", "3", "Quinn", "uuid-e3", "", nil)
	r := e.do("POST", "/api/players/erase/preview", map[string]any{"sessionId": id}, nil, c)
	e.expect(r, 503, "internal")
	if r.H.Get("Retry-After") == "" {
		t.Fatal("no Retry-After")
	}
}
