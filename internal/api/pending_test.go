// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/audit"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/fleet"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/idp"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/instance"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/runtime"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

// countService counts the actions it gets.
type countService struct {
	n    atomic.Int32
	hold chan struct{} // an action lasts until it is closed (nil: no time)
}

func (*countService) Kind() string                           { return runtime.KindSystemd }
func (*countService) Status(context.Context) (string, error) { return runtime.Active, nil }
func (c *countService) Do(context.Context, string) (string, error) {
	c.n.Add(1)
	if c.hold != nil {
		<-c.hold
	}
	return "", nil
}

// queueEnv is a panel whose servers have a service and a player who leaves when empty is set.
func queueEnv(t *testing.T) (e *testEnv, svc *countService, empty *atomic.Bool) {
	svc, empty = &countService{}, &atomic.Bool{}
	var fl *fleet.Fleet
	e = setup(t, func(d *Deps) {
		fl = serviceFleet(t, d, svc)
		d.Fleet = fl
	})
	e.fleet = fl
	e.leaveWhen(empty)
	return e, svc, empty
}

// serviceFleet loads the servers of the database as a start of the commander does; each has the service svc.
func serviceFleet(t *testing.T, d *Deps, svc *countService) *fleet.Fleet {
	t.Helper()
	fl := fleet.New(d.Config.Engine.DB, testBox(t, d.Config.DataDir), instance.Deps{Bans: d.Bans, History: d.History, Audit: d.Audit, Driver: svc, NoJitter: true,
		PlayerEvery: 40 * time.Millisecond, GameEvery: time.Second, InfoEvery: time.Second, ServiceEvery: 40 * time.Millisecond,
		RunCommand: func(context.Context, []string) (string, error) { return "", nil }})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); fl.Shutdown() })
	if err := fl.Load(ctx); err != nil {
		t.Fatal(err)
	}
	return fl
}

// leaveWhen takes the player off the game while empty is set.
func (e *testEnv) leaveWhen(empty *atomic.Bool) {
	orig := e.rcon.CurrentHandler()
	e.rcon.SetHandler(func(cmd string) ([][]string, string) {
		rows, errText := orig(cmd)
		if empty.Load() && strings.HasPrefix(cmd, "ClientVarList") {
			rows = rows[:1]
		}
		return rows, errText
	})
}

// A cancel that comes too late is 409 and leaves no audit row.
func TestCancelOfARunningActionIs409(t *testing.T) {
	e, svc, empty := queueEnv(t)
	svc.hold = make(chan struct{})
	var once sync.Once
	letGo := func() { once.Do(func() { close(svc.hold) }) }
	t.Cleanup(letGo)
	c := e.login()
	path := "/api/servers/" + e.addServer(c) + "/runtime"
	if r := e.do("POST", path, m{"action": "restart_when_empty"}, nil, c); r.Code != 200 {
		t.Fatalf("queue: %d %s", r.Code, r.Body)
	}
	empty.Store(true)
	e.waitFor("the restart", func() bool { return svc.n.Load() == 1 })
	if r := e.do("POST", path, m{"action": "cancel_pending"}, nil, c); r.Code != 409 || errCode(r.Body) != "server_busy" {
		t.Fatalf("cancel: %d %s", r.Code, r.Body)
	}
	letGo()
	e.waitFor("the end of the restart", func() bool {
		r := e.do("POST", path, m{"action": "cancel_pending"}, nil, c)
		return r.Code == 200 // it is over: nothing waits, nothing is cancelled
	})
	for _, r := range e.auditRows(audit.Runtime) {
		if r.Target == "cancel_pending" {
			t.Fatal("audited as cancelled")
		}
	}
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
		lose   func(e *testEnv, uid string, tk madeToken, admin string)
		tok    bool
		own    bool // the token belongs to olga
		update bool
		runs   bool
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
		"update, kept": {lose: func(*testEnv, string, madeToken, string) {}, update: true, runs: true},
		"update, only the restart left": {lose: func(e *testEnv, uid string, _ madeToken, _ string) {
			if err := e.rbac.PutRole(rbac.Role{ID: "restarter", Name: "Restarter", Perms: []rbac.Perm{rbac.ServersView, rbac.ServerRuntime}}); err != nil {
				e.t.Fatal(err)
			}
			if _, err := e.rbac.AddBinding("restarter", rbac.UserSubject(uid), rbac.AllScope); err != nil {
				e.t.Fatal(err)
			}
			for _, b := range e.rbac.BindingsOf(rbac.UserSubject(uid)) {
				if b.RoleID == rbac.RoleAdmin {
					e.rbac.RemoveBinding(b.ID)
				}
			}
		}, update: true},
		"token expired": {lose: func(e *testEnv, _ string, tk madeToken, _ string) {
			if _, err := e.st.DB.Exec(`UPDATE api_tokens SET expires_at=? WHERE id=?`, store.Time(time.Now().Add(-time.Minute)), tk.ID); err != nil {
				e.t.Fatal(err)
			}
		}, tok: true},
		"token of an account, kept": {lose: func(*testEnv, string, madeToken, string) {}, tok: true, own: true, runs: true},
		// only the flag: SetDisabled revokes the token as well
		"token of a disabled account": {lose: func(e *testEnv, uid string, _ madeToken, _ string) {
			if _, err := e.st.DB.Exec(`UPDATE users SET disabled=1 WHERE id=?`, uid); err != nil {
				e.t.Fatal(err)
			}
		}, tok: true, own: true},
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
				by := admin
				if tc.own {
					by = c
				}
				tk = e.mkToken(by, "ci", bind(rbac.RoleAdmin, rbac.AllScope))
				hdr, c, actorID = bearer(tk.Secret), "", "token:"+tk.ID
			}
			action, calls := "restart_when_empty", int32(1)
			if tc.update {
				action, calls = "update_when_empty", 2 // stop and start
				sum, err := e.fleet.Add(fleet.Input{Name: "Updated", Host: "127.0.0.1", RconPort: e.rcon.Port(), Password: "pw",
					Runtime: "systemd", Unit: "u.service", UpdateCommand: "/opt/update.sh"})
				if err != nil {
					t.Fatal(err)
				}
				id = sum.ID
				e.waitFor("the player", func() bool { in, _ := e.fleet.Get(id); return in.Summary().Players == 1 })
			}
			if r := e.do("POST", "/api/servers/"+id+"/runtime", m{"action": action}, hdr, c); r.Code != 200 {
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
					if r.ActorID == actorID && r.Target == action && strings.HasPrefix(r.Detail, want) {
						return true
					}
				}
				return false
			})
			time.Sleep(150 * time.Millisecond)
			if !tc.runs {
				calls = 0
			}
			if svc.n.Load() != calls {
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

// The account comes from a login provider, and the commander was down when it had to be asked again: the action waits
// for the answer. It neither runs for an account that was closed meanwhile nor is dropped for groups nobody asked for.
func TestQueuedActionWaitsForTheProviderAfterADowntime(t *testing.T) {
	type start struct {
		p     *provWorld
		ip    *idp.Service
		ahead *atomic.Int64 // the clock of ip runs ahead by this
	}
	sweep := func(s start) { s.ip.Sweep(context.Background()) }
	refuse := func(s start) {
		s.p.oidc.RefreshFail, s.p.oidc.RefreshError = 400, "invalid_grant"
		sweep(s)
	}
	takeAway := func(s start) {
		s.p.oidc.Groups["g"] = []string{}
		sweep(s)
	}
	fail := func(s start) {
		s.p.oidc.RefreshFail = 503
		sweep(s)
	}
	const valid, expired = 2 * time.Hour, 9 * time.Hour // both overdue: the refresh is hourly, groups last four hours
	for name, tc := range map[string]struct {
		asked     time.Duration // the provider answered that long ago
		direct    bool          // the right comes from a binding of the account, not from a group
		tok       bool          // an API token of the account queued it
		noRefresh bool
		then      func(start) // the action waits until this is called (nil: it is decided at once)
		runs      bool
	}{
		"asked lately":                       {asked: 30 * time.Minute, runs: true},
		"groups valid, provider confirms":    {asked: valid, then: sweep, runs: true},
		"groups valid, group taken away":     {asked: valid, then: takeAway},
		"groups valid, provider fails":       {asked: valid, then: fail, runs: true},
		"groups valid, no refresh token":     {asked: valid, noRefresh: true, runs: true},
		"direct binding, provider confirms":  {asked: valid, direct: true, then: sweep, runs: true},
		"direct binding, account closed":     {asked: valid, direct: true, then: refuse},
		"token, account of the owner closed": {asked: valid, direct: true, tok: true, then: refuse},
		"groups expired, provider confirms":  {asked: expired, then: sweep, runs: true},
		"groups expired, provider refuses":   {asked: expired, then: refuse},
		"groups expired, group taken away":   {asked: expired, then: takeAway},
		"groups expired, no refresh token":   {asked: expired, noRefresh: true},
		"groups expired, provider never answers": {asked: expired, then: func(s start) {
			fail(s)
			time.Sleep(200 * time.Millisecond)
			if in, _ := s.p.fleet.Get("gamma"); in.Summary().Pending == nil {
				s.p.t.Fatal("an error of the provider was read as a refusal")
			}
			s.ahead.Store(int64(idp.Grace + time.Minute))
		}},
	} {
		t.Run(name, func(t *testing.T) {
			p := newProvWorld(t)
			p.oidc.Groups["g"] = []string{"ops"}
			if !tc.direct {
				p.expect(p.groupBinding("group:keycloak:ops", rbac.RoleAdmin, m{"kind": "all"}), 201, "")
			}
			session, _ := p.oidcLogin("g")
			uid := p.meOf(session)["userId"].(string)
			if tc.direct {
				if _, err := p.rbac.AddBinding(rbac.RoleAdmin, rbac.UserSubject(uid), rbac.AllScope); err != nil {
					t.Fatal(err)
				}
			}
			actorID := uid
			if tc.tok {
				tk, _, err := p.au.CreateToken("ci", uid, uid, 0)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := p.rbac.AddBinding(rbac.RoleAdmin, rbac.TokenSubject(tk.ID), rbac.AllScope); err != nil {
					t.Fatal(err)
				}
				actorID = "token:" + tk.ID
			}
			p.fleet.Shutdown()

			svc, empty := &countService{}, &atomic.Bool{}
			p.leaveWhen(empty)
			d := p.srv.d
			before := serviceFleet(t, &d, svc)
			if _, err := before.Add(fleet.Input{Name: "Gamma", Host: "127.0.0.1", RconPort: p.rcon.Port(), Password: "pw", Runtime: "systemd", Unit: "g.service"}); err != nil {
				t.Fatal(err)
			}
			in, _ := before.Get("gamma")
			if err := in.SetPendingBy(instance.Queuer{ID: actorID, Name: "g"}, "restart"); err != nil {
				t.Fatal(err)
			}
			before.Shutdown()

			answered := time.Now().Add(-tc.asked)
			if _, err := p.st.DB.Exec(`UPDATE identities SET last_ok_at=?,valid_until=? WHERE user_id=?`,
				store.Time(answered), store.Time(answered.Add(idp.RefreshEvery+idp.Grace)), uid); err != nil {
				t.Fatal(err)
			}
			if tc.noRefresh {
				if _, err := p.st.DB.Exec(`UPDATE identities SET refresh_enc='' WHERE user_id=?`, uid); err != nil {
					t.Fatal(err)
				}
			}
			box, err := idp.NewBox(d.Config.DataDir)
			if err != nil {
				t.Fatal(err)
			}
			ip, err := idp.New(p.st, box, p.idp.PublicURL)
			if err != nil {
				t.Fatal(err)
			}
			ahead := &atomic.Int64{}
			ip.Now = func() time.Time { return time.Now().Add(time.Duration(ahead.Load())) }
			ip.HTTP = p.idp.HTTP
			empty.Store(true)
			p.fleet = serviceFleet(t, &d, svc)
			d.IDP, d.Fleet, d.RBAC.Servers = ip, p.fleet, p.fleet.Refs
			newServer(d) // wires the rights

			if tc.then != nil {
				time.Sleep(400 * time.Millisecond)
				if in, _ := p.fleet.Get("gamma"); svc.n.Load() != 0 || in.Summary().Pending == nil {
					t.Fatalf("decided before the provider was asked: %d actions, pending %v", svc.n.Load(), in.Summary().Pending)
				}
				tc.then(start{p, ip, ahead})
			}
			want := "cancelled: "
			if tc.runs {
				want = "started: "
			}
			p.waitFor("the audit row "+want, func() bool {
				for _, r := range p.auditRows(audit.Runtime) {
					if r.ActorID == actorID && strings.HasPrefix(r.Detail, want) {
						return true
					}
				}
				return false
			})
			if !tc.runs && svc.n.Load() != 0 {
				t.Fatal("ran without the right")
			}
		})
	}
}
