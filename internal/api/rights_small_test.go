// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"testing"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
)

// Issue #91 (rights 1): an upload that adopts a binding of a stronger account is judged like one that makes it.
func TestUploadCannotAdoptABindingOfAStrongerAccount(t *testing.T) {
	t.Parallel()
	e := setup(t)
	e.login()
	c := e.authAdmin("rbacadmin", rbac.RBACManage)
	e.newUser("victim", rbac.RoleSuperAdmin, rbac.AllScope) // made in the UI
	r := e.putConfig(c, "version: 1\nbindings:\n  - role: Super admin\n    user: victim\n    scope: {kind: all}\n    adopt: true\n")
	if r.Code != 422 || !hasCode(problemsOf(t, r), "forbidden_grant") {
		t.Fatalf("adopting a Super admin binding: %d %s", r.Code, r.Body)
	}
}

// Issue #91 (rights 2): a binding is not taken from an account that holds more than the caller may manage.
func TestRemoveBindingChecksTheAccountItBelongsTo(t *testing.T) {
	t.Parallel()
	e := setup(t)
	e.login()
	actor := e.authAdmin("binder", rbac.RBACManage)
	if _, err := e.rbac.AddBinding(rbac.RoleModerator, rbac.UserSubject(e.userIDByName("binder")), rbac.AllScope); err != nil {
		t.Fatal(err)
	}
	actor = e.loginAs("binder", "a-long-enough-pass") // a new binding ended its session
	e.newUser("victim", rbac.RoleModerator, rbac.AllScope)
	vid := e.userIDByName("victim")
	if _, err := e.rbac.AddBinding(rbac.RoleSuperAdmin, rbac.UserSubject(vid), rbac.AllScope); err != nil {
		t.Fatal(err)
	}
	var mod int64
	for _, b := range e.rbac.BindingsOf(rbac.UserSubject(vid)) {
		if b.RoleID == rbac.RoleModerator {
			mod = b.ID
		}
	}
	e.expect(e.do("DELETE", "/api/bindings/"+itoa(mod), nil, nil, actor), 403, "forbidden")
	if len(e.rbac.BindingsOf(rbac.UserSubject(vid))) != 2 {
		t.Fatal("the binding was removed")
	}
}

// Issue #91 (rights 3): a role PATCH that changes nothing signs nobody out.
func TestEmptyRolePatchKeepsTheHoldersSignedIn(t *testing.T) {
	t.Parallel()
	e := setup(t)
	admin := e.login()
	role, err := e.rbac.CreateRole(nil, "Watcher", []rbac.Perm{rbac.ServersView})
	if err != nil {
		t.Fatal(err)
	}
	holder := e.newUser("holder", role.ID, rbac.AllScope)
	e.expect(e.do("PATCH", "/api/roles/"+role.ID, map[string]any{}, nil, admin), 200, "")
	e.expect(e.do("PATCH", "/api/roles/"+role.ID, map[string]any{"name": "Watcher", "permissions": []string{"servers.view"}}, nil, admin), 200, "")
	e.expect(e.do("GET", "/api/auth/me", nil, nil, holder), 200, "")
	// a real change still ends them
	e.expect(e.do("PATCH", "/api/roles/"+role.ID, map[string]any{"name": "Watchers"}, nil, admin), 200, "")
	e.expect(e.do("GET", "/api/auth/me", nil, nil, holder), 401, "unauthorized")
}

// Issue #91 (rights 4): the token form does not tell a caller which server ids exist.
func TestTokenFormDoesNotTellWhichServerIDsExist(t *testing.T) {
	t.Parallel()
	e := setup(t)
	admin := e.login()
	hidden := e.addNamed(admin, "Hidden", nil)
	seen := e.addNamed(admin, "Seen", nil)
	scoped := e.newUser("scoped", rbac.RoleViewer, rbac.Scope{Kind: rbac.ScopeServers, Servers: []string{seen}})
	mk := func(id string) map[string]any {
		return map[string]any{"name": "t", "bindings": []any{bind(rbac.RoleViewer, rbac.Scope{Kind: rbac.ScopeServers, Servers: []string{id}})}}
	}
	// a server that exists but is hidden, and one that does not exist, answer alike
	e.expect(e.do("POST", "/api/tokens", mk(hidden), nil, scoped), 403, "forbidden")
	e.expect(e.do("POST", "/api/tokens", mk("nope"), nil, scoped), 403, "forbidden")
	e.expect(e.do("POST", "/api/tokens", mk(seen), nil, scoped), 201, "")
	// a caller who sees every server is told
	e.expect(e.do("POST", "/api/tokens", mk("nope"), nil, admin), 400, "invalid_server")
}

// Issue #91 (rights 7): deleting a login provider disables its accounts, so the caller must be allowed to manage each.
func TestDeleteProviderNeedsMayManageOfEveryLinkedAccount(t *testing.T) {
	p := newProvWorld(t)
	p.oidcLogin("sub-1")
	pu, _ := p.au.FindProviderUser("keycloak", "sub-1")
	if _, err := p.rbac.AddBinding(rbac.RoleSuperAdmin, rbac.UserSubject(pu.ID), rbac.AllScope); err != nil {
		t.Fatal(err)
	}
	authman := p.custom("authman", "Auth manager", []rbac.Perm{rbac.AuthManage})
	p.expect(p.do("DELETE", "/api/providers/keycloak", nil, nil, authman), 403, "forbidden")
	if _, found := p.idp.Get("keycloak"); !found {
		t.Fatal("the provider was deleted")
	}
	if u, _ := p.au.UserByID(pu.ID); u.Disabled {
		t.Fatal("the stronger account was disabled")
	}
	p.expect(p.do("DELETE", "/api/providers/keycloak", nil, nil, p.admin), 204, "")
}

// Issue #91 (rights 8): the ban list names only the tags a server of the reader carries, and counts the others.
func TestBanListHidesTagsOfInvisibleServers(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.expect(w.do("POST", "/api/bans", map[string]any{"name": "Cheat", "hwid": "zzz-1-2-3", "reason": "x", "reach": "tags", "tags": []string{"eu", "us"}}, nil, w.admin), 201, "")
	got := w.rawBans(w.mod, "")
	if len(got) != 1 || len(got[0]["tags"].([]any)) != 1 || got[0]["tags"].([]any)[0] != "eu" || got[0]["hiddenTags"] != float64(1) {
		t.Fatalf("moderator of the eu servers: %v", got)
	}
	got = w.rawBans(w.admin, "")
	if len(got[0]["tags"].([]any)) != 2 || got[0]["hiddenTags"] != nil {
		t.Fatalf("admin: %v", got)
	}
}
