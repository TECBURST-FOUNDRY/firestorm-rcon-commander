// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"strings"
	"testing"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/audit"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

// Round 3, point 7: a second administrator that was only invited (no password yet) does not count as somebody who can
// log in, also after the command line's reset: the one working administrator still cannot disable itself.
func TestOnlyWorkingAdministratorStaysAfterTheHostResetsAnInvitedOne(t *testing.T) {
	w := newWorld(t)
	id, _ := w.invite(w.admin, "second", m{"roleId": rbac.RoleSuperAdmin, "scope": m{"kind": "all"}})
	adminID := w.userID("admin")
	before := w.do("PATCH", "/api/users/"+adminID, m{"disabled": true}, nil, w.admin)
	if before.Code == 200 || before.Code == 204 {
		t.Fatalf("setup of the test: the only working administrator disabled itself: %d %s", before.Code, before.Body)
	}
	if _, _, err := w.otherProcess().HostPasswordReset(id); err != nil {
		t.Fatal(err)
	}
	r := w.do("PATCH", "/api/users/"+adminID, m{"disabled": true}, nil, w.admin)
	if r.Code != before.Code || errCode(r.Body) != errCode(before.Body) {
		t.Fatalf("after the reset of the invited account: %d %s (before: %d %s)", r.Code, r.Body, before.Code, before.Body)
	}
}

func (w *world) linkLives(tok string) bool {
	w.t.Helper()
	_, _, err := w.au.LookupInvite(tok, nil)
	return err == nil
}

// Round 3, point 2: the link the command line made (-reset-password) is the way back in for the host; it survives
// when the access of its account grows. The link of a person is revoked then, as before.
func TestHostLinkSurvivesGrowthOfAccess(t *testing.T) {
	w := newWorld(t)
	cli := w.otherProcess()
	hostLink := func(id string) string {
		t.Helper()
		tok, _, err := cli.HostPasswordReset(id)
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}
	t.Run("own binding", func(t *testing.T) {
		w.newUser("boss", rbac.RoleViewer, rbac.AllScope)
		id := w.userID("boss")
		tok := hostLink(id)
		w.expect(w.do("POST", "/api/users/"+id+"/bindings", bind(rbac.RoleModerator, rbac.AllScope), nil, w.admin), 201, "")
		if !w.linkLives(tok) {
			t.Fatal("a new binding revoked the host's link")
		}
	})
	t.Run("role gains a permission", func(t *testing.T) {
		role := w.mustRole("Ops", rbac.ServersView)
		w.newUser("opsman", role, rbac.AllScope)
		id := w.userID("opsman")
		tok := hostLink(id)
		w.expect(w.do("PATCH", "/api/roles/"+role, m{"permissions": []string{"servers.view", "log.view"}}, nil, w.admin), 200, "")
		if !w.linkLives(tok) {
			t.Fatal("the growth of a role revoked the host's link")
		}
	})
	t.Run("tags of a server change", func(t *testing.T) {
		w.newUser("tagmod", rbac.RoleModerator, tagScope("eu"))
		id := w.userID("tagmod")
		tok := hostLink(id)
		w.expect(w.do("PATCH", "/api/servers/"+w.us1, m{"tags": []string{"us", "eu"}}, nil, w.admin), 200, "")
		if !w.linkLives(tok) {
			t.Fatal("a tag change revoked the host's link")
		}
	})
	t.Run("the link of a person is revoked as before", func(t *testing.T) {
		role := w.mustRole("Ops2", rbac.ServersView)
		id, tok := w.invite(w.admin, "newbie", m{"roleId": role, "scope": m{"kind": "all"}})
		w.expect(w.do("PATCH", "/api/roles/"+role, m{"permissions": []string{"servers.view", "log.view"}}, nil, w.admin), 200, "")
		if w.linkLives(tok) {
			t.Fatalf("the invite of %s lives after its role grew", id)
		}
	})
}

// Round 3, point 3: a role the file's name is pinned to grows. The file binds "Ops" to bob, who does not exist yet:
// the entry waits and the name is pinned to the role. Whoever adds rbac.manage to that role hands bob that
// permission at the apply, so the grant ceiling of the file's binding counts, pinned or not.
func TestGrowthOfAPinnedRoleNeedsTheCeilingOfTheFileBinding(t *testing.T) {
	p := newProvWorld(t)
	ops := p.mustRole("Ops", rbac.ServersView)
	p.hostFile(t, opsFile) // bob does not exist: the entry waits, "Ops" is pinned to the role
	if pins := p.st.Setting("config_role_pins"); !strings.Contains(pins, ops) {
		t.Fatalf("the name is not pinned: %q", pins)
	}
	grown := []string{"servers.view", "rbac.manage"}
	_, op := p.groupHolder() // everything, through groups only: a binding of a person is direct
	waitingBinding(t, p.do("PATCH", "/api/roles/"+ops, m{"permissions": grown}, nil, op))
	// with a rename too
	waitingBinding(t, p.do("PATCH", "/api/roles/"+ops, m{"name": "Ops renamed", "permissions": grown}, nil, op))
	// a rename without growth keeps the pin exemption: the file's binding follows the role whatever it is called
	p.expect(p.do("PATCH", "/api/roles/"+ops, m{"name": "Ops renamed"}, nil, op), 200, "")
	// less is no growth
	p.expect(p.do("PATCH", "/api/roles/"+ops, m{"permissions": []string{"servers.view"}}, nil, op), 200, "")
	// an actor with direct rights may, and so may the owner
	p.expect(p.do("PATCH", "/api/roles/"+ops, m{"permissions": grown}, nil, p.admin), 200, "")
}

// Round 3, point 3: the same for an actor whose rights are direct: the ceiling is met.
func TestGrowthOfAPinnedRoleByAnActorWithDirectRightsPasses(t *testing.T) {
	p := newProvWorld(t)
	ops := p.mustRole("Ops", rbac.ServersView)
	p.hostFile(t, opsFile)
	opID, _ := p.groupHolder()
	direct := p.mustRole("Direct", allPerms()...)
	if _, err := p.rbac.AddBinding(direct, rbac.UserSubject(opID), rbac.AllScope); err != nil {
		t.Fatal(err)
	}
	op, _ := p.oidcLogin("op")
	p.expect(p.do("PATCH", "/api/roles/"+ops, m{"permissions": []string{"servers.view", "rbac.manage"}}, nil, op), 200, "")
}

func (w *world) bindingsLeft(subject string) int {
	w.t.Helper()
	var n int
	if err := w.st.DB.QueryRow(`SELECT COUNT(*) FROM bindings WHERE subject=?`, subject).Scan(&n); err != nil {
		w.t.Fatal(err)
	}
	return n
}

func (w *world) auditHas(action, targetPart string) bool {
	w.t.Helper()
	rows, _, err := w.audit.Search(audit.Query{Action: action, Limit: 200})
	if err != nil {
		w.t.Fatal(err)
	}
	for _, e := range rows {
		if strings.Contains(e.Target, targetPart) {
			return true
		}
	}
	return false
}

// Round 3, point 4: a binding of a token that no longer lives (expired, revoked by an older version that left the
// binding behind, or with no token row at all) does not hold its role: the role can be deleted, the bindings go with
// it and the audit says so. A live token still holds it.
func TestRoleOfATokenThatNoLongerLivesCanBeDeleted(t *testing.T) {
	w := newWorld(t)
	live := func(role, name string) madeToken {
		return w.mkToken(w.admin, name, bind(role, rbac.AllScope))
	}
	t.Run("expired", func(t *testing.T) {
		role := w.mustRole("Ops", rbac.ServersView)
		tk := live(role, "ci")
		w.expect(w.do("DELETE", "/api/roles/"+role, nil, nil, w.admin), 409, "") // alive: it holds the role
		w.st.DB.Exec(`UPDATE api_tokens SET expires_at='2020-01-01T00:00:00Z' WHERE id=?`, tk.ID)
		w.expect(w.do("DELETE", "/api/roles/"+role, nil, nil, w.admin), 204, "")
		if n := w.bindingsLeft("token:" + tk.ID); n != 0 {
			t.Fatalf("%d bindings of the expired token are left", n)
		}
		if !w.auditHas(audit.BindingRemove, "token:"+tk.ID) {
			t.Fatal("no audit row names the bindings that were removed")
		}
	})
	t.Run("revoked by an older version", func(t *testing.T) {
		role := w.mustRole("Ops2", rbac.ServersView)
		tk := live(role, "ci2")
		w.st.DB.Exec(`UPDATE api_tokens SET revoked_at='2025-01-01T00:00:00Z' WHERE id=?`, tk.ID) // the binding stays
		w.expect(w.do("DELETE", "/api/roles/"+role, nil, nil, w.admin), 204, "")
		if n := w.bindingsLeft("token:" + tk.ID); n != 0 {
			t.Fatalf("%d bindings of the revoked token are left", n)
		}
	})
	t.Run("no token at all", func(t *testing.T) {
		role := w.mustRole("Ops3", rbac.ServersView)
		if _, err := w.rbac.AddBinding(role, rbac.TokenSubject("t_gone"), rbac.AllScope); err != nil {
			t.Fatal(err)
		}
		w.expect(w.do("DELETE", "/api/roles/"+role, nil, nil, w.admin), 204, "")
		if n := w.bindingsLeft("token:t_gone"); n != 0 {
			t.Fatalf("%d bindings of a token that does not exist are left", n)
		}
	})
	t.Run("a person's binding and a live token still hold the role", func(t *testing.T) {
		role := w.mustRole("Ops4", rbac.ServersView)
		tk := live(role, "ci4")
		w.newUser("holder", role, rbac.AllScope)
		w.st.DB.Exec(`UPDATE api_tokens SET revoked_at='2025-01-01T00:00:00Z' WHERE id=?`, tk.ID)
		w.expect(w.do("DELETE", "/api/roles/"+role, nil, nil, w.admin), 409, "") // bound to a person
		if n := w.bindingsLeft("token:" + tk.ID); n != 0 {
			t.Fatalf("a refused deletion must still not keep the dead token's binding: %d", n)
		}
	})
}

// Round 3, point 4: the owner is reset (the command line ends the tokens) between the making of the token and of its
// binding: the token is dead by then, so it holds no binding, no token is reported as made, and the role stays free.
func TestTokenWhoseOwnerWasResetBeforeItsBindingGetsNone(t *testing.T) {
	w := newWorld(t)
	boss := w.newUser("boss", rbac.RoleSuperAdmin, rbac.AllScope)
	role := w.mustRole("Ops", rbac.ServersView)
	adminID := w.userID("admin")
	cli := w.otherProcess()
	old := w.rbac.OnGrow
	fired := false
	w.rbac.OnGrow = func(ids []string) error { // runs before the binding is written
		if !fired && len(ids) > 0 && strings.HasPrefix(ids[0], "token:") {
			fired = true
			if _, _, err := cli.HostPasswordReset(adminID); err != nil {
				t.Error(err)
			}
		}
		return old(ids)
	}
	r := w.do("POST", "/api/tokens", m{"name": "ci", "bindings": []any{bind(role, rbac.AllScope)}}, nil, w.admin)
	if !fired {
		t.Fatal("the test did not reach the binding")
	}
	if r.Code != 401 {
		t.Fatalf("a token whose owner was reset in between: %d %s", r.Code, r.Body)
	}
	var id string
	w.st.DB.QueryRow(`SELECT id FROM api_tokens WHERE name='ci'`).Scan(&id)
	if id == "" {
		t.Fatal("test setup: no token row")
	}
	if n := w.bindingsLeft("token:" + id); n != 0 {
		t.Fatalf("%d bindings of the dead token are left", n)
	}
	w.expect(w.do("DELETE", "/api/roles/"+role, nil, nil, boss), 204, "")
}

// tokenRequestHeld starts a request that makes a token for the session and holds it after it counted the account's
// live tokens (before the token is inserted); between runs while it waits, and its answer comes back.
func (w *world) tokenRequestHeld(session, name string, between func()) (resp, int) {
	w.t.Helper()
	hit, release := storetest.PauseAfter(w.t, func(q string) bool {
		return strings.Contains(q, "FROM api_tokens WHERE owner_id=? AND revoked_at IS NULL")
	})
	done := make(chan resp, 1)
	go func() {
		done <- w.do("POST", "/api/tokens", m{"name": name, "bindings": []any{bind(rbac.RoleModerator, rbac.AllScope)}}, nil, session)
	}()
	<-hit
	between()
	release()
	r := <-done
	var n int
	w.st.DB.QueryRow(`SELECT COUNT(*) FROM api_tokens WHERE name=?`, name).Scan(&n)
	return r, n
}

// Round 3, point 6: a session that ends while its token request runs makes no token (CreateTokenWhile): the end of
// the session had already revoked the tokens the account had, so a token made now would outlive it.
func TestSessionEndedWhileTheTokenRequestRunsMakesNoToken(t *testing.T) {
	w := newWorld(t)
	ann := w.newUser("ann", rbac.RoleModerator, rbac.AllScope)
	r, n := w.tokenRequestHeld(ann, "ci", func() {
		if err := w.au.RevokeUsers(w.userID("ann")); err != nil {
			t.Error(err)
		}
	})
	if r.Code != 401 || n != 0 {
		t.Fatalf("a token request whose session ended: %d %s, %d tokens", r.Code, r.Body, n)
	}
}

// Round 3, point 7: two tabs with one session. The password is changed in one tab (its session lives on) while the
// other makes a token: the token is not made, and the answer is 409 credentials_changed, not 401: the person is not
// logged out, they try again.
func TestPasswordChangedInAnotherTabAnswers409NotLoggedOut(t *testing.T) {
	w := newWorld(t)
	ann := w.newUser("ann", rbac.RoleModerator, rbac.AllScope)
	r, n := w.tokenRequestHeld(ann, "ci", func() {
		w.expect(w.do("POST", "/api/auth/password", m{"current": "a-long-enough-pass", "next": "a-new-long-pass-1"}, nil, ann), 204, "")
	})
	if r.Code != 409 || !strings.Contains(string(r.Body), `"reason":"credentials_changed"`) || n != 0 {
		t.Fatalf("the token request of a tab that did not know the new password: %d %s, %d tokens", r.Code, r.Body, n)
	}
	if !w.au.Valid(ann) {
		t.Fatal("the session ended")
	}
	// the second try works
	w.mkToken(ann, "ci", bind(rbac.RoleModerator, rbac.AllScope))
}

// Round 3, point 6: "no user at all" is judged while running too: a provider account that appears while the setup is
// open (another process, or a login that began before) closes it, and the code can no longer make a Super admin.
func TestProviderAccountAppearingWhileTheSetupIsOpenClosesIt(t *testing.T) {
	p, code := freshProviderInstall(t)
	p.expect(p.do("GET", "/api/setup", nil, nil, ""), 200, "")
	if _, _, err := p.au.ProviderUser("keycloak", "sub-new", "New"); err != nil {
		t.Fatal(err)
	}
	if p.au.SetupOpen() {
		t.Fatal("the setup is open although an account exists")
	}
	p.expect(p.do("GET", "/api/setup", nil, nil, ""), 404, "")
	r := p.do("POST", "/api/setup", m{"code": code, "username": "boss", "password": "a-long-enough-pass"}, nil, "")
	if r.Code != 404 && r.Code != 403 {
		t.Fatalf("the setup made an account after another one existed: %d %s", r.Code, r.Body)
	}
	if _, ok := p.au.UserByName("boss"); ok {
		t.Fatal("a local account was made")
	}
}
