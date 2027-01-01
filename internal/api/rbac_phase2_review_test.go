// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Regression tests for the security review of PR #45 (RBAC phase 2): each one failed on 875e215.
package api

import (
	"encoding/json"
	"fmt"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/audit"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/auth"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
)

func superAll() m { return m{"roleId": rbac.RoleSuperAdmin, "scope": m{"kind": "all"}} }

func globals(t *testing.T, e *testEnv, c string) int {
	r := e.do("GET", "/api/auth/me", nil, nil, c)
	if r.Code != 200 {
		return -1
	}
	return len(jm(t, r)["globalPermissions"].([]any))
}

// P1a: an account manager (users.manage only) keeps the invite link of a new account;
// a Super admin later makes that account Super admin; the manager accepts the link.
func TestReview45InviteOutlivesPromotionNewUser(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	mgr := w.custom("mgr", "Account manager", []rbac.Perm{rbac.UsersManage})
	id, tok := w.invite(mgr, "alice")
	// the Super admin promotes alice (the account the manager created for her)
	w.expect(w.do("POST", "/api/users/"+id+"/bindings", superAll(), nil, w.admin), 201, "")
	c, r := w.accept(tok, "attacker-chosen-password")
	t.Logf("accept by the manager after promotion: %d; globals of the new session: %d (Super admin has 9)", r.Code, globals(t, w.testEnv, c))
	if r.Code == 204 && globals(t, w.testEnv, c) == 9 {
		t.Errorf("VULN: users.manage-only manager became Super admin through a pre-promotion invite")
	}
}

// P1b: reset variant. Existing account bob (no bindings, has a password) is re-invited by the
// manager; nothing changes for bob; later bob is promoted; the manager's link resets bob's password.
func TestReview45ResetInviteOutlivesPromotion(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	mgr := w.custom("mgr", "Account manager", []rbac.Perm{rbac.UsersManage})
	bobC := w.newUser("bob", "", rbac.Scope{})
	bobID := w.userID("bob")
	r := w.expect(w.do("POST", "/api/users/"+bobID+"/invite", nil, nil, mgr), 201, "")
	tok := jm(t, r)["token"].(string)
	w.expect(w.do("GET", "/api/auth/me", nil, nil, bobC), 200, "") // bob notices nothing
	w.expect(w.do("POST", "/api/users/"+bobID+"/bindings", superAll(), nil, w.admin), 201, "")
	// the direct reset is refused now (ceiling) ...
	w.expect(w.do("POST", "/api/users/"+bobID+"/invite", nil, nil, mgr), 403, "forbidden")
	// ... but the old link still works
	c, ar := w.accept(tok, "attacker-chosen-password")
	t.Logf("old reset link after promotion: %d, globals %d", ar.Code, globals(t, w.testEnv, c))
	if ar.Code == 204 && globals(t, w.testEnv, c) == 9 {
		t.Errorf("VULN: reset link created before promotion takes over the now Super admin account")
	}
}

// P1c: the inviter loses users.manage (binding removed); its pending link still works.
func TestReview45InviteOutlivesInviterDemotion(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.custom("mgr", "Account manager", []rbac.Perm{rbac.UsersManage})
	bobC := w.newUser("bob", rbac.RoleViewer, rbac.AllScope)
	_ = bobC
	// give mgr the viewer perms too so it may reset bob
	w.expect(w.do("POST", "/api/users/"+w.userID("mgr")+"/bindings", m{"roleId": rbac.RoleViewer, "scope": m{"kind": "all"}}, nil, w.admin), 201, "")
	mgr := w.loginAs("mgr", "a-long-enough-pass")
	r := w.expect(w.do("POST", "/api/users/"+w.userID("bob")+"/invite", nil, nil, mgr), 201, "")
	tok := jm(t, r)["token"].(string)
	for _, b := range w.rbac.BindingsOf(rbac.UserSubject(w.userID("mgr"))) {
		w.rbac.RemoveBinding(b.ID)
	}
	_, ar := w.accept(tok, "attacker-chosen-password")
	t.Logf("link of a demoted inviter: %d", ar.Code)
	if ar.Code == 204 {
		t.Errorf("VULN: a reset link survives the inviter losing users.manage")
	}
}

// P2: a stolen session of a users.manage holder resets its own password via a self-invite:
// no current password, no w: throttle, and the owner's sessions end.
func TestReview45SelfInviteSkipsCurrentPassword(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	mgrOwner := w.custom("mgr", "Account manager", []rbac.Perm{rbac.UsersManage})
	stolen := w.loginAs("mgr", "a-long-enough-pass")
	r := w.do("POST", "/api/users/"+w.userID("mgr")+"/invite", nil, nil, stolen)
	t.Logf("self invite: %d", r.Code)
	if r.Code != 201 {
		return
	}
	tok := jm(t, r)["token"].(string)
	_, ar := w.accept(tok, "thief-password-123")
	owner := w.do("GET", "/api/auth/me", nil, nil, mgrOwner).Code
	old := w.do("POST", "/api/auth/login", m{"username": "mgr", "password": "a-long-enough-pass"}, nil, "").Code
	t.Logf("accept %d, owner's session now %d, owner's password now %d", ar.Code, owner, old)
	if ar.Code == 204 && owner == 401 && old == 401 {
		t.Errorf("VULN: session thief changed the password without the current one and logged the owner out")
	}
}

func proxiedNow(e *testEnv) {
	e.srv.d.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}
}

// P3a: 10 addresses x 10 wrong codes close the first-run setup for everyone, the owner's right code included.
func TestReview45SetupGlobalCapLocksOwnerOut(t *testing.T) {
	t.Parallel()
	e, code := freshInstall(t)
	proxiedNow(e)
	for ip := 1; ip <= 10; ip++ {
		for i := 0; i < 10; i++ {
			e.do("POST", "/api/setup", m{"code": "WRONG", "username": "x", "password": "a-long-enough-pass"}, map[string]string{"X-Forwarded-For": fmt.Sprintf("198.51.100.%d", ip)}, "")
		}
	}
	r := e.do("POST", "/api/setup", m{"code": code, "username": "owner", "password": "a-long-enough-pass"}, map[string]string{"X-Forwarded-For": "203.0.113.7"}, "")
	t.Logf("owner with the right code from a fresh address after 100 wrong guesses from 10 addresses: %d %s", r.Code, r.Body)
	if r.Code == 429 {
		t.Errorf("VULN: unauthenticated DoS of the first-run setup")
	}
}

// P3b: 10 addresses x 20 bogus tokens close every invite link for everyone.
func TestReview45InviteGlobalCapLocksInviteesOut(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	proxiedNow(w.testEnv)
	_, tok := w.invite(w.admin, "newbie")
	bogus := strings.Repeat("A", 43)
	for ip := 1; ip <= 10; ip++ {
		for i := 0; i < 20; i++ {
			w.do("POST", "/api/invite/lookup", m{"token": bogus}, map[string]string{"X-Forwarded-For": fmt.Sprintf("198.51.100.%d", ip)}, "")
		}
	}
	r := w.do("POST", "/api/invite/accept", m{"token": tok, "password": "a-long-enough-pass"}, map[string]string{"X-Forwarded-For": "203.0.113.7"}, "")
	t.Logf("invitee with a valid link after 200 bogus lookups: %d", r.Code)
	if r.Code == 429 {
		t.Errorf("VULN: unauthenticated DoS of all invite links")
	}
}

// P4: the principal is computed before adminMu; a request waiting on the lock runs with grants removed meanwhile.
func TestReview45StalePrincipalAcrossAdminMu(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	mgr := w.custom("mgr", "Account manager", []rbac.Perm{rbac.UsersManage, rbac.RBACManage, rbac.ServersView, rbac.LogView, rbac.HistoryView, rbac.BansView})
	mgrID := w.userID("mgr")
	w.srv.adminMu.Lock()
	done := make(chan resp, 1)
	go func() {
		done <- w.do("POST", "/api/users", m{"username": "late", "bindings": []m{{"roleId": rbac.RoleViewer, "scope": m{"kind": "all"}}}}, nil, mgr)
	}()
	time.Sleep(300 * time.Millisecond)
	for _, b := range w.rbac.BindingsOf(rbac.UserSubject(mgrID)) {
		if err := w.rbac.RemoveBinding(b.ID); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.au.SetDisabled(mgrID, true); err != nil {
		t.Fatal(err)
	}
	w.srv.adminMu.Unlock()
	r := <-done
	t.Logf("request authorised before demotion+disable, run after: %d %s", r.Code, r.Body)
	if r.Code == 201 {
		t.Errorf("VULN: a demoted and disabled actor's queued request still created an account with a binding")
	}
}

// P5: an invited (passwordless) Super admin counts for the lockout rule.
func TestReview45LockoutCountsPasswordlessSuperAdmin(t *testing.T) {
	t.Parallel()
	e := setup(t)
	admin := e.login()
	var list []m
	jsonInto(e, admin, &list)
	adminID := list[0]["id"].(string)
	id2, _ := e.invite(admin, "second", superAll())
	e.expect(e.do("DELETE", "/api/users/"+id2+"/invite", nil, nil, admin), 204, "")
	r := e.do("PATCH", "/api/users/"+adminID, m{"disabled": true}, nil, admin)
	t.Logf("disable the only Super admin with a password while 'second' has none and no link: %d", r.Code)
	if r.Code == 200 {
		t.Errorf("VULN: no account can log in as Super admin any more (no password, no pending invite)")
	}
}

func jsonInto(e *testEnv, c string, v any) {
	r := e.do("GET", "/api/users", nil, nil, c)
	if err := jsonUnmarshal(r.Body, v); err != nil {
		e.t.Fatal(err)
	}
}

// P6: audit.view everywhere + servers.view on eu only still reads us1 rows.
func TestReview45AuditEverywhereIgnoresServersView(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.audit.Add(audit.Entry{Actor: "ann", ServerID: w.us1, Action: audit.PlayerAction, Target: "kick secret-us-row"})
	w.newUser("aud", w.mustRole("Audit only", rbac.AuditView), rbac.AllScope)
	uid := w.userID("aud")
	w.rbac.AddBinding(rbac.RoleViewer, rbac.UserSubject(uid), tagScope("eu"))
	c := w.loginAs("aud", "a-long-enough-pass")
	r := w.do("GET", "/api/audit", nil, nil, c)
	vis := w.do("GET", "/api/servers/"+w.us1, nil, nil, c).Code
	t.Logf("GET /api/servers/us1: %d; audit contains us1 row: %v", vis, strings.Contains(string(r.Body), "secret-us-row"))
	if vis == 404 && strings.Contains(string(r.Body), "secret-us-row") {
		t.Errorf("DEVIATION: audit rows of a server the reader may not view")
	}
}

// P7: an rbac.manage holder strips a permission it does not hold from a role bound to someone else.
func TestReview45RoleEditRemovesWhatEditorLacks(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ed := w.custom("editor", "Role editor", []rbac.Perm{rbac.RBACManage})
	ops, err := w.rbac.CreateRole(nil, "Ops", []rbac.Perm{rbac.ServersView, rbac.PlayersViewIdentifiers, rbac.ConsoleRun})
	if err != nil {
		t.Fatal(err)
	}
	w.newUser("opsuser", ops.ID, rbac.AllScope)
	r := w.do("PATCH", "/api/roles/"+ops.ID, m{"permissions": []string{"servers.view"}}, nil, ed)
	opsBinding := w.rbac.BindingsOf(rbac.UserSubject(w.userID("opsuser")))[0].ID
	rb := w.do("DELETE", fmt.Sprintf("/api/bindings/%d", opsBinding), nil, nil, ed)
	t.Logf("edit role (remove console.run, identifiers): %d; remove the same binding: %d", r.Code, rb.Code)
	if r.Code == 200 && rb.Code == 403 {
		t.Errorf("INCONSISTENT: the role edit takes away what the binding removal protects")
	}
}

// P8: a binding by tag passes the ceiling with a servers-scoped grant on today's servers of that tag;
// the next server with the tag widens the binding past the actor (no servers.tags needed).
func TestReview45TagBindingWidensPastCeiling(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	rl, _ := w.rbac.CreateRole(nil, "Binder", []rbac.Perm{rbac.RBACManage})
	w.newUser("lead", rl.ID, rbac.AllScope)
	leadID := w.userID("lead")
	w.rbac.AddBinding(rbac.RoleModerator, rbac.UserSubject(leadID), rbac.Scope{Kind: rbac.ScopeServers, Servers: []string{w.us1}})
	lead := w.loginAs("lead", "a-long-enough-pass")
	w.newUser("puppet", "", rbac.Scope{})
	puppetID := w.userID("puppet")
	r := w.do("POST", "/api/users/"+puppetID+"/bindings", m{"roleId": rbac.RoleModerator, "scope": m{"kind": "tags", "tags": []string{"us"}}}, nil, lead)
	t.Logf("lead (moderator on us1 only) binds puppet moderator on tag us: %d", r.Code)
	// self variant: the same binding to itself (before the fleet grows)
	r2 := w.do("POST", "/api/users/"+leadID+"/bindings", m{"roleId": rbac.RoleModerator, "scope": m{"kind": "tags", "tags": []string{"us"}}}, nil, lead)
	t.Logf("lead binds itself moderator on tag us: %d", r2.Code)
	us2 := w.addNamed(w.admin, "US Two", []string{"us"}) // routine fleet growth by the owner
	pp := w.rbac.Principal(puppetID, "puppet")
	lp := w.rbac.Principal(leadID, "lead")
	t.Logf("on the new server us2: puppet kick=%v, lead kick=%v (lead's own tag binding: %v)", w.rbac.Can(pp, rbac.PlayersKick, us2), w.rbac.Can(lp, rbac.PlayersKick, us2), r2.Code == 201)
	if r.Code == 201 && w.rbac.Can(pp, rbac.PlayersKick, us2) {
		t.Errorf("CEILING BYPASS: the grantee holds more than the granter")
	}
}

func jsonUnmarshal(b []byte, v any) error { return jsonStd(b, v) }

var jsonStd = json.Unmarshal

// P1d: the inviter is disabled, or deleted, after making a reset link; the link still works.
func TestReview45InviteOutlivesInviterDisableDelete(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"disable", "delete"} {
		w := newWorld(t)
		w.custom("mgr", "Account manager", []rbac.Perm{rbac.UsersManage})
		mgr := w.loginAs("mgr", "a-long-enough-pass")
		w.newUser("bob", "", rbac.Scope{})
		r := w.expect(w.do("POST", "/api/users/"+w.userID("bob")+"/invite", nil, nil, mgr), 201, "")
		tok := jm(t, r)["token"].(string)
		mgrID := w.userID("mgr")
		if how == "disable" {
			w.expect(w.do("PATCH", "/api/users/"+mgrID, m{"disabled": true}, nil, w.admin), 200, "")
		} else {
			w.expect(w.do("DELETE", "/api/users/"+mgrID, nil, nil, w.admin), 204, "")
		}
		_, ar := w.accept(tok, "attacker-chosen-password")
		t.Logf("inviter %sd, its reset link: %d", how, ar.Code)
		if ar.Code == 204 {
			t.Errorf("VULN: link of a %sd inviter still resets the account", how)
		}
	}
}

// ---- more cases of the same findings ----

// C1: a role edit that widens a role must end the pending invites of its holders.
func TestReview45InviteOutlivesRoleWidening(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	mgr := w.custom("mgr", "Account manager", []rbac.Perm{rbac.UsersManage, rbac.ServersView})
	rl, err := w.rbac.CreateRole(nil, "Watcher", []rbac.Perm{rbac.ServersView})
	if err != nil {
		t.Fatal(err)
	}
	w.newUser("bob", rl.ID, rbac.AllScope)
	r := w.expect(w.do("POST", "/api/users/"+w.userID("bob")+"/invite", nil, nil, mgr), 201, "")
	tok := jm(t, r)["token"].(string)
	w.expect(w.do("PATCH", "/api/roles/"+rl.ID, m{"permissions": []string{"servers.view", "users.manage", "rbac.manage"}}, nil, w.admin), 200, "")
	if _, ar := w.accept(tok, "attacker-chosen-password"); ar.Code != 404 {
		t.Fatalf("link made before the role grew works: %d", ar.Code)
	}
}

// C1: a tag change that widens a tag scope ends the pending invites of tag-scoped users.
func TestReview45InviteOutlivesTagChange(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.custom("mgr", "Account manager", []rbac.Perm{rbac.UsersManage})
	w.rbac.AddBinding(rbac.RoleModerator, rbac.UserSubject(w.userID("mgr")), rbac.AllScope)
	mgr := w.loginAs("mgr", "a-long-enough-pass")
	w.newUser("bob", rbac.RoleModerator, tagScope("eu"))
	r := w.expect(w.do("POST", "/api/users/"+w.userID("bob")+"/invite", nil, nil, mgr), 201, "")
	tok := jm(t, r)["token"].(string)
	// another server joins tag eu: bob's access grows
	w.expect(w.do("PATCH", "/api/servers/"+w.us1, m{"tags": []string{"us", "eu"}}, nil, w.admin), 200, "")
	if _, ar := w.accept(tok, "attacker-chosen-password"); ar.Code != 404 {
		t.Fatalf("link made before a tag change works: %d", ar.Code)
	}
}

// C1: a new server that carries the tag widens tag scopes too (the usual way a tag scope grows).
func TestReview45InviteOutlivesNewTaggedServer(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.custom("mgr", "Account manager", []rbac.Perm{rbac.UsersManage})
	w.rbac.AddBinding(rbac.RoleModerator, rbac.UserSubject(w.userID("mgr")), rbac.AllScope)
	mgr := w.loginAs("mgr", "a-long-enough-pass")
	r := w.expect(w.do("POST", "/api/users/"+w.userID("mod")+"/invite", nil, nil, mgr), 201, "")
	tok := jm(t, r)["token"].(string)
	w.addNamed(w.admin, "EU Three", []string{"eu"})
	if _, ar := w.accept(tok, "attacker-chosen-password"); ar.Code != 404 {
		t.Fatalf("link made before a tagged server joined works: %d", ar.Code)
	}
}

// C1: the link of an unchanged, authorised creator still works, and a Super admin's too.
func TestReview45InviteOfAuthorisedCreatorStillWorks(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	mgr := w.custom("mgr", "Account manager", []rbac.Perm{rbac.UsersManage})
	_, tok := w.invite(mgr, "alice")
	if _, ar := w.accept(tok, "a-long-enough-pass"); ar.Code != 204 {
		t.Fatalf("accept: %d", ar.Code)
	}
	_, tok2 := w.invite(w.admin, "carol", superAll())
	if _, ar := w.accept(tok2, "a-long-enough-pass"); ar.Code != 204 {
		t.Fatalf("Super admin's link: %d", ar.Code)
	}
}

// C1: a lookup says "invalid" for a link whose creator lost its authority.
func TestReview45LookupFollowsTheCreator(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.custom("mgr", "Account manager", []rbac.Perm{rbac.UsersManage})
	mgr := w.loginAs("mgr", "a-long-enough-pass")
	_, tok := w.invite(mgr, "alice")
	w.expect(w.do("POST", "/api/invite/lookup", m{"token": tok}, nil, ""), 200, "")
	w.expect(w.do("PATCH", "/api/users/"+w.userID("mgr"), m{"disabled": true}, nil, w.admin), 200, "")
	w.expect(w.do("POST", "/api/invite/lookup", m{"token": tok}, nil, ""), 404, "invite_invalid")
}

// C1: migration 5 revokes the pending invites (their creator is unknown).
func TestReview45MigrationRevokesPendingInvites(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	_, tok := w.invite(w.admin, "alice")
	// as left behind by an older version: no creator id
	if _, err := w.st.DB.Exec(`UPDATE invites SET created_by_id=''`); err != nil {
		t.Fatal(err)
	}
	if _, ar := w.accept(tok, "a-long-enough-pass"); ar.Code != 404 {
		t.Fatalf("invite without a known creator works: %d", ar.Code)
	}
}

// I1: nobody resets another's password through ... oneself; a Super admin neither.
func TestReview45SelfInviteRefusedForSuperAdminToo(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.expect(w.do("POST", "/api/users/"+w.userID("admin")+"/invite", nil, nil, w.admin), 403, "forbidden")
	// another account's reset still works
	w.expect(w.do("POST", "/api/users/"+w.userID("mod")+"/invite", nil, nil, w.admin), 201, "")
}

// I2: the per-client limit stays.
func TestReview45PerClientGuessLimitRemains(t *testing.T) {
	t.Parallel()
	e, _ := freshInstall(t)
	proxiedNow(e)
	hdr := map[string]string{"X-Forwarded-For": "198.51.100.1"}
	var last int
	for i := 0; i < setupMaxFails+1; i++ {
		last = e.do("POST", "/api/setup", m{"code": "WRONG", "username": "xyz", "password": "a-long-enough-pass"}, hdr, "").Code
	}
	if last != 429 {
		t.Fatalf("one client is not limited: %d", last)
	}
}

// I3: a tags binding needs a grant that covers the tag; all scope or the same tag do.
func TestReview45TagBindingCeilingCases(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	rl, _ := w.rbac.CreateRole(nil, "Binder", []rbac.Perm{rbac.RBACManage})
	w.newUser("lead", rl.ID, rbac.AllScope)
	leadID := w.userID("lead")
	w.rbac.AddBinding(rbac.RoleModerator, rbac.UserSubject(leadID), tagScope("eu"))
	lead := w.loginAs("lead", "a-long-enough-pass")
	w.newUser("puppet", "", rbac.Scope{})
	pid := w.userID("puppet")
	bind := func(sc m) int {
		return w.do("POST", "/api/users/"+pid+"/bindings", m{"roleId": rbac.RoleModerator, "scope": sc}, nil, lead).Code
	}
	if c := bind(m{"kind": "tags", "tags": []string{"eu"}}); c != 201 {
		t.Fatalf("same tag: %d", c)
	}
	if c := bind(m{"kind": "tags", "tags": []string{"eu", "us"}}); c != 403 {
		t.Fatalf("one tag more: %d", c)
	}
	if c := bind(m{"kind": "tags", "tags": []string{"nope"}}); c != 403 {
		t.Fatalf("unused tag: %d", c)
	}
	if c := bind(m{"kind": "servers", "servers": []string{w.eu1, w.eu2}}); c != 201 {
		t.Fatalf("servers carrying the tag: %d", c)
	}
	if c := bind(m{"kind": "servers", "servers": []string{w.us1}}); c != 403 {
		t.Fatalf("server outside: %d", c)
	}
	// a scope-all grant covers any tag
	w.rbac.AddBinding(rbac.RoleModerator, rbac.UserSubject(leadID), rbac.AllScope)
	lead = w.loginAs("lead", "a-long-enough-pass")
	if c := bind(m{"kind": "tags", "tags": []string{"us", "brandnew"}}); c != 201 {
		t.Fatalf("all scope: %d", c)
	}
}

// I3: MayManage uses the same rule: a manager with servers-scoped grants may not manage a tag-bound account.
func TestReview45MayManageTagScope(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	rl, _ := w.rbac.CreateRole(nil, "Acct", []rbac.Perm{rbac.UsersManage})
	w.newUser("mgr", rl.ID, rbac.AllScope)
	mid := w.userID("mgr")
	w.rbac.AddBinding(rbac.RoleModerator, rbac.UserSubject(mid), rbac.Scope{Kind: rbac.ScopeServers, Servers: []string{w.eu1, w.eu2}})
	mgr := w.loginAs("mgr", "a-long-enough-pass")
	w.expect(w.do("POST", "/api/users/"+w.userID("mod")+"/invite", nil, nil, mgr), 403, "forbidden") // mod: moderator on tag eu
}

// I4: the other direction of I4: an editor that holds what it removes may remove it.
func TestReview45RoleEditRemovalNeedsThePermission(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ops, _ := w.rbac.CreateRole(nil, "Ops", []rbac.Perm{rbac.ServersView, rbac.PlayersViewIdentifiers, rbac.ConsoleRun})
	w.newUser("opsuser", ops.ID, rbac.AllScope)
	holder := w.custom("holder", "Holder", []rbac.Perm{rbac.RBACManage, rbac.ServersView, rbac.PlayersViewIdentifiers, rbac.ConsoleRun})
	w.expect(w.do("PATCH", "/api/roles/"+ops.ID, m{"permissions": []string{"servers.view"}}, nil, holder), 200, "")
	w.expect(w.do("PATCH", "/api/roles/"+ops.ID, m{"name": "Ops 2"}, nil, holder), 200, "")
}

// I5: an invited Super admin counts once it has a password; a disabled one never.
func TestReview45LockoutCountsAccountsThatCanLogIn(t *testing.T) {
	t.Parallel()
	e := setup(t)
	admin := e.login()
	var list []m
	jsonInto(e, admin, &list)
	adminID := list[0]["id"].(string)
	_, tok := e.invite(admin, "second", superAll())
	e.expect(e.do("PATCH", "/api/users/"+adminID, m{"disabled": true}, nil, admin), 409, "lockout") // second has no password yet
	if _, ar := e.accept(tok, "a-long-enough-pass"); ar.Code != 204 {
		t.Fatalf("accept: %d", ar.Code)
	}
	e.expect(e.do("PATCH", "/api/users/"+adminID, m{"disabled": true}, nil, admin), 200, "")
}

// I6: audit.view everywhere: rows of servers the reader cannot view are gone, with filter and total;
// global rows and rows of deleted servers stay.
func TestReview45AuditEverywhereKeepsGlobalRows(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.audit.Add(audit.Entry{Actor: "ann", ServerID: w.us1, Action: audit.PlayerAction, Target: "kick secret-us-row"})
	w.audit.Add(audit.Entry{Actor: "ann", ServerID: w.eu1, Action: audit.PlayerAction, Target: "kick eu-row"})
	w.audit.Add(audit.Entry{Actor: "ann", Action: audit.UserCreate, Target: "global-row"})
	w.audit.Add(audit.Entry{Actor: "ann", ServerID: "gone01", Action: audit.PlayerAction, Target: "deleted-server-row"})
	w.newUser("aud", w.mustRole("Audit only", rbac.AuditView), rbac.AllScope)
	w.rbac.AddBinding(rbac.RoleViewer, rbac.UserSubject(w.userID("aud")), tagScope("eu"))
	c := w.loginAs("aud", "a-long-enough-pass")
	body := string(w.do("GET", "/api/audit", nil, nil, c).Body)
	for _, want := range []string{"eu-row", "global-row", "deleted-server-row"} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %s", want)
		}
	}
	if strings.Contains(body, "secret-us-row") {
		t.Error("row of a server the reader may not view")
	}
	r := w.do("GET", "/api/audit?server="+w.us1, nil, nil, c)
	if n := r.H.Get("X-Total-Count"); n != "0" {
		t.Errorf("server filter answers for an invisible server: total %s", n)
	}
}

// M1: a request that waited for the lock after its session ended does nothing.
func TestReview45LateRequestOfRevokedSessionDoesNothing(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	mgr := w.custom("mgr", "Account manager", []rbac.Perm{rbac.UsersManage})
	w.srv.adminMu.Lock()
	done := make(chan resp, 1)
	go func() { done <- w.do("POST", "/api/users", m{"username": "late"}, nil, mgr) }()
	time.Sleep(300 * time.Millisecond)
	w.au.RevokeUsers(w.userID("mgr"))
	w.srv.adminMu.Unlock()
	if r := <-done; r.Code != 401 && r.Code != 403 {
		t.Fatalf("late request: %d %s", r.Code, r.Body)
	}
	for _, u := range listUsersOf(w.testEnv) {
		if u.Username == "late" {
			t.Fatal("account created")
		}
	}
}

// M3: disabling revokes the pending invites of the account, enabling does not revive them.
func TestReview45DisableRevokesInvites(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	id, tok := w.invite(w.admin, "alice")
	w.expect(w.do("PATCH", "/api/users/"+id, m{"disabled": true}, nil, w.admin), 200, "")
	w.expect(w.do("PATCH", "/api/users/"+id, m{"disabled": false}, nil, w.admin), 200, "")
	if _, ar := w.accept(tok, "a-long-enough-pass"); ar.Code != 404 {
		t.Fatalf("old link revived: %d", ar.Code)
	}
}

// M4: usernames of new accounts; display and role names without format characters.
func TestReview45NamesAreRestricted(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	for _, bad := range []string{"ab", strings.Repeat("a", 33), "аdmin", "ad\u200bmin", "ad\u202emin", "a\x1bbc", "has space", "a/b", "ünï", "a@b"} {
		w.expect(w.do("POST", "/api/users", m{"username": bad}, nil, w.admin), 400, "bad_request")
	}
	for _, ok := range []string{"abc", "A.b-c_9", strings.Repeat("a", 32)} {
		w.expect(w.do("POST", "/api/users", m{"username": ok}, nil, w.admin), 201, "")
	}
	w.expect(w.do("POST", "/api/users", m{"username": "ABC"}, nil, w.admin), 409, "user_taken") // case-insensitive
	for _, bad := range []string{"Zero\u200bWidth", "Bidi\u202eName", "Tab\tName", "Esc\x1bName"} {
		w.expect(w.do("POST", "/api/users", m{"username": "dispname", "displayName": bad}, nil, w.admin), 400, "bad_request")
		w.expect(w.do("POST", "/api/roles", m{"name": bad, "permissions": []string{"servers.view"}}, nil, w.admin), 400, "bad_request")
	}
	w.expect(w.do("POST", "/api/roles", m{"name": "Müller Ørsted 管理", "permissions": []string{"servers.view"}}, nil, w.admin), 201, "")
	// the existing user "admin" keeps working
	w.loginAs("admin", w.pw)
}

// M5: a PATCH with an invalid part applies nothing.
func TestReview45PatchIsAllOrNothing(t *testing.T) {
	t.Parallel()
	e := setup(t)
	admin := e.login()
	var list []m
	jsonInto(e, admin, &list)
	adminID := list[0]["id"].(string)
	e.expect(e.do("PATCH", "/api/users/"+adminID, m{"displayName": "Renamed", "disabled": true}, nil, admin), 409, "lockout")
	e.expect(e.do("PATCH", "/api/users/"+adminID, m{"displayName": "Bad\u200bName"}, nil, admin), 400, "bad_request")
	e.expect(e.do("PATCH", "/api/users/"+adminID, m{"displayName": "Renamed", "disabled": true}, nil, admin), 409, "lockout")
	jsonInto(e, admin, &list)
	if list[0]["displayName"] == "Renamed" {
		t.Fatal("the rename was applied although the request failed")
	}
}

// M6: a failed creation is undone and logged: user.create first, user.delete (rolled back) after.
func TestReview45FailedCreateIsLogged(t *testing.T) {
	t.Parallel()
	storetest.SkipOnPostgres(t, "makes a write fail with a SQLite trigger")
	w := newWorld(t)
	if _, err := w.st.DB.Exec(`CREATE TRIGGER no_invites BEFORE INSERT ON invites BEGIN SELECT RAISE(ABORT,'no'); END`); err != nil {
		t.Fatal(err)
	}
	r := w.do("POST", "/api/users", m{"username": "alice", "bindings": []m{{"roleId": rbac.RoleViewer, "scope": m{"kind": "all"}}}}, nil, w.admin)
	if r.Code != 500 {
		t.Fatalf("want 500, got %d %s", r.Code, r.Body)
	}
	for _, u := range listUsersOf(w.testEnv) {
		if u.Username == "alice" {
			t.Fatal("account left behind")
		}
	}
	var seq []string
	rows, _, _ := w.audit.Search(audit.Query{Limit: 200})
	for i := len(rows) - 1; i >= 0; i-- {
		if rows[i].Target == "alice" {
			seq = append(seq, rows[i].Action)
		}
	}
	if got := strings.Join(seq, ","); got != audit.UserCreate+","+audit.BindingAdd+","+audit.UserDelete {
		t.Fatalf("audit rows of the rolled back account: %s", got)
	}
}

// M7: a binding for an account needs the ceiling over that account, too.
func TestReview45AddBindingChecksTheTarget(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	rl, _ := w.rbac.CreateRole(nil, "Binder", []rbac.Perm{rbac.RBACManage})
	w.newUser("lead", rl.ID, rbac.AllScope)
	w.rbac.AddBinding(rbac.RoleViewer, rbac.UserSubject(w.userID("lead")), rbac.AllScope)
	lead := w.loginAs("lead", "a-long-enough-pass")
	// lead holds the viewer role, but the target (Super admin) holds far more
	w.expect(w.do("POST", "/api/users/"+w.userID("admin")+"/bindings", m{"roleId": rbac.RoleViewer, "scope": m{"kind": "all"}}, nil, lead), 403, "forbidden")
	w.expect(w.do("POST", "/api/users/"+w.userID("viewer")+"/bindings", m{"roleId": rbac.RoleViewer, "scope": m{"kind": "all"}}, nil, lead), 201, "")
}

// M8: resetting the account that still has the initial password clears the flag and the file.
func TestReview45ResetOfAdminClearsInitialPassword(t *testing.T) {
	t.Parallel()
	e := setup(t)
	admin := e.login()
	_, tok := e.invite(admin, "boss", superAll())
	boss, ar := e.accept(tok, "a-long-enough-pass")
	if ar.Code != 204 {
		t.Fatal(ar.Code)
	}
	if !e.au.InitialPassword() {
		t.Fatal("setup: the flag should be set")
	}
	r := e.expect(e.do("POST", "/api/users/"+idOf(e, boss, "admin")+"/invite", nil, nil, boss), 201, "")
	if _, ar := e.accept(jm(t, r)["token"].(string), "another-long-password"); ar.Code != 204 {
		t.Fatal(ar.Code)
	}
	if e.au.InitialPassword() {
		t.Error("initial-password flag survives the reset")
	}
	if _, err := os.Stat(e.au.InitialPath()); err == nil {
		t.Error("initial-password file survives the reset")
	}
}

func idOf(e *testEnv, cookie, name string) string {
	var list []m
	jsonInto(e, cookie, &list)
	for _, u := range list {
		if u["username"] == name {
			return u["id"].(string)
		}
	}
	e.t.Fatalf("no user %s", name)
	return ""
}

// M9: a reader without rbac.manage sees the role and kind of a binding, not its scope values.
func TestReview45UserListHidesScopesFromUsersManageOnly(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	um := w.custom("usermgr", "Users only", []rbac.Perm{rbac.UsersManage})
	for _, c := range []string{um, w.admin} {
		r := w.do("GET", "/api/users/"+w.userID("mod"), nil, nil, c)
		sc := jm(t, r)["bindings"].([]any)[0].(m)["scope"].(m)
		_, has := sc["tags"]
		if (c == um) == has {
			t.Fatalf("scope values for the wrong reader (usermgr=%v): %v", c == um, sc)
		}
		if sc["kind"] != "tags" {
			t.Fatalf("kind: %v", sc)
		}
	}
}

func listUsersOf(e *testEnv) []auth.UserInfo {
	l, err := e.au.ListUsers()
	if err != nil {
		e.t.Fatal(err)
	}
	return l
}

// C1: the creator of a link still manages users, but lost what it would take to manage this one.
func TestInviteEndsWhenItsCreatorMayNoLongerManageTheAccount(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.custom("mgr", "Account manager", []rbac.Perm{rbac.UsersManage})
	mod, err := w.rbac.AddBinding(rbac.RoleModerator, rbac.UserSubject(w.userID("mgr")), rbac.AllScope)
	if err != nil {
		t.Fatal(err)
	}
	mgr := w.loginAs("mgr", "a-long-enough-pass")
	r := w.expect(w.do("POST", "/api/users/"+w.userID("mod")+"/invite", nil, nil, mgr), 201, "")
	tok := jm(t, r)["token"].(string)
	w.expect(w.do("POST", "/api/invite/lookup", m{"token": tok}, nil, ""), 200, "")
	w.expect(w.do("DELETE", fmt.Sprintf("/api/bindings/%d", mod.ID), nil, nil, w.admin), 204, "")
	if _, ar := w.accept(tok, "attacker-chosen-password"); ar.Code != 404 {
		t.Fatalf("the link opens an account its creator may not manage any more: %d", ar.Code)
	}
}
