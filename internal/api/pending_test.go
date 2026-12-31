// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/audit"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/fleet"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/instance"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/runtime"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

// countService counts the actions it gets.
type countService struct{ n atomic.Int32 }

func (*countService) Kind() string                           { return runtime.KindSystemd }
func (*countService) Status(context.Context) (string, error) { return runtime.Active, nil }
func (c *countService) Do(context.Context, string) (string, error) {
	c.n.Add(1)
	return "", nil
}

// queueEnv is a panel whose servers have a service and a player who leaves when empty is set.
func queueEnv(t *testing.T) (e *testEnv, svc *countService, empty *atomic.Bool) {
	svc, empty = &countService{}, &atomic.Bool{}
	var fl *fleet.Fleet
	e = setup(t, func(d *Deps) {
		fl = fleet.New(d.Config.Engine.DB, instance.Deps{Bans: d.Bans, History: d.History, Audit: d.Audit, Driver: svc, NoJitter: true,
			PlayerEvery: 40 * time.Millisecond, GameEvery: time.Second, InfoEvery: time.Second, ServiceEvery: 40 * time.Millisecond})
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(func() { cancel(); fl.Shutdown() })
		if err := fl.Load(ctx); err != nil {
			t.Fatal(err)
		}
		d.Fleet = fl
	})
	e.fleet = fl
	orig := e.rcon.CurrentHandler()
	e.rcon.SetHandler(func(cmd string) ([][]string, string) {
		rows, errText := orig(cmd)
		if empty.Load() && strings.HasPrefix(cmd, "ClientVarList") {
			rows = rows[:1]
		}
		return rows, errText
	})
	return e, svc, empty
}

// Queueing and cancelling need the database: 503, and the answer does not claim anything.
func TestWhenEmptyWithoutTheDatabaseIs503(t *testing.T) {
	e, _, _ := queueEnv(t)
	c := e.login()
	path := "/api/servers/" + e.addServer(c) + "/runtime"
	write := func(q string) bool {
		return strings.Contains(q, "settings") && !strings.HasPrefix(q, "SELECT")
	}
	storetest.Fail(t, e.st, write)
	if r := e.do("POST", path, m{"action": "restart_when_empty"}, nil, c); r.Code != 503 || errCode(r.Body) != "internal" {
		t.Fatalf("queue: %d %s", r.Code, r.Body)
	}
	storetest.Heal(e.st)
	if r := e.do("POST", path, m{"action": "restart_when_empty"}, nil, c); r.Code != 200 || !strings.Contains(string(r.Body), `"pending":{"kind":"restart"`) {
		t.Fatalf("queue: %d %s", r.Code, r.Body)
	}
	storetest.Fail(t, e.st, write)
	if r := e.do("POST", path, m{"action": "cancel_pending"}, nil, c); r.Code != 503 {
		t.Fatalf("cancel: %d %s", r.Code, r.Body)
	}
	storetest.Heal(e.st)
	if r := e.do("POST", path, m{"action": "cancel_pending"}, nil, c); r.Code != 200 || !strings.Contains(string(r.Body), `"pending":null`) {
		t.Fatalf("cancel: %d %s", r.Code, r.Body)
	}
}

// A queued action runs under the rights its account has when it starts.
func TestQueuedActionNeedsTheRightAtItsStart(t *testing.T) {
	for name, tc := range map[string]struct {
		lose func(e *testEnv, uid string, tk madeToken, admin string)
		tok  bool
		runs bool
	}{
		"right kept":       {lose: func(*testEnv, string, madeToken, string) {}, runs: true},
		"token, kept":      {lose: func(*testEnv, string, madeToken, string) {}, tok: true, runs: true},
		"account deleted":  {lose: func(e *testEnv, uid string, _ madeToken, _ string) { e.au.DeleteUser(uid) }},
		"account disabled": {lose: func(e *testEnv, uid string, _ madeToken, _ string) { e.au.SetDisabled(uid, true) }},
		"role taken away": {lose: func(e *testEnv, uid string, _ madeToken, _ string) {
			for _, b := range e.rbac.BindingsOf(rbac.UserSubject(uid)) {
				e.rbac.RemoveBinding(b.ID)
			}
		}},
		"token revoked": {lose: func(e *testEnv, _ string, tk madeToken, _ string) { e.au.RevokeToken(tk.ID) }, tok: true},
	} {
		t.Run(name, func(t *testing.T) {
			e, svc, empty := queueEnv(t)
			admin := e.login()
			id := e.addServer(admin)
			c := e.newUser("olga", rbac.RoleAdmin, rbac.AllScope)
			uid := e.userIDByName("olga")
			var tk madeToken
			hdr, actorID := map[string]string(nil), uid
			if tc.tok {
				tk = e.mkToken(admin, "ci", bind(rbac.RoleAdmin, rbac.AllScope))
				hdr, c, actorID = bearer(tk.Secret), "", "token:"+tk.ID
			}
			if r := e.do("POST", "/api/servers/"+id+"/runtime", m{"action": "restart_when_empty"}, hdr, c); r.Code != 200 {
				t.Fatalf("queue: %d %s", r.Code, r.Body)
			}
			tc.lose(e, uid, tk, admin)
			empty.Store(true)
			want := "cancelled: "
			if tc.runs {
				want = "started: "
			}
			e.waitFor("the audit row "+want, func() bool {
				for _, r := range e.auditRows(audit.Runtime) {
					if r.ActorID == actorID && r.Target == "restart_when_empty" && strings.HasPrefix(r.Detail, want) {
						return true
					}
				}
				return false
			})
			time.Sleep(150 * time.Millisecond)
			if got := svc.n.Load() == 1; got != tc.runs {
				t.Fatalf("service actions: %d, should run: %v", svc.n.Load(), tc.runs)
			}
			if in, _ := e.fleet.Get(id); in.Summary().Pending != nil {
				t.Fatal("still queued")
			}
		})
	}
}

// After a removal of a binding whose outcome is unknown, memory misses the binding although it may still be there: the
// action waits until the bindings are read again, it is not dropped.
func TestQueuedActionWaitsWhileTheRightsAreStale(t *testing.T) {
	e, svc, empty := queueEnv(t)
	id := e.addServer(e.login())
	c := e.newUser("olga", rbac.RoleAdmin, rbac.AllScope)
	if r := e.do("POST", "/api/servers/"+id+"/runtime", m{"action": "restart_when_empty"}, nil, c); r.Code != 200 {
		t.Fatalf("queue: %d %s", r.Code, r.Body)
	}
	storetest.Fail(t, e.st, func(q string) bool {
		return strings.Contains(q, "DELETE FROM bindings") || strings.Contains(q, "FROM bindings ORDER BY id")
	})
	b := e.rbac.BindingsOf(rbac.UserSubject(e.userIDByName("olga")))
	if len(b) != 1 || e.rbac.RemoveBinding(b[0].ID) == nil || !e.rbac.Stale() {
		t.Fatal("the rights are not stale")
	}
	empty.Store(true)
	time.Sleep(400 * time.Millisecond)
	in, _ := e.fleet.Get(id)
	if svc.n.Load() != 0 || in.Summary().Pending == nil {
		t.Fatalf("decided on unknown rights: %d actions, pending %v", svc.n.Load(), in.Summary().Pending)
	}
	storetest.Heal(e.st)
	e.waitFor("the restart", func() bool { return svc.n.Load() == 1 })
}
