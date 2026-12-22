// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

// Regression tests of the second security review of PR #51 (I4b, P1, m2, m4). Each began as a proof of concept that
// passed on the reviewed code ("VULNERABLE"); here the same steps must end without the escalation.

import (
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/idp"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
)

func globalPerms() []rbac.Perm {
	var global []rbac.Perm
	for _, c := range rbac.Catalogue {
		if c.Global {
			global = append(global, c.Perm)
		}
	}
	return global
}

// I4b: two group-bound roles that together hold every Super admin permission never let a member of both groups
// make a direct Super admin: what a group gives never authorises a direct grant.
func TestSplitRolesOnGroupsCannotMintSuperAdmin(t *testing.T) {
	p := newProvWorld(t)
	plat, err := p.rbac.CreateRole(nil, "Platform", globalPerms())
	if err != nil {
		t.Fatal(err)
	}
	p.expect(p.groupBinding("group:keycloak:ops", rbac.RoleAdmin, m{"kind": "all"}), 201, "")
	p.expect(p.groupBinding("group:keycloak:owners", plat.ID, m{"kind": "all"}), 201, "")
	p.oidc.Groups["mallory"] = []string{"ops", "owners"}
	s, _ := p.oidcLogin("mallory")
	id := p.idOf(s)
	before := p.rbac.SuperAdmins()
	p.expect(p.do("POST", "/api/users/"+id+"/bindings", superAll(), nil, s), 403, "forbidden")
	// nor can she make direct copies of what the groups give her
	p.expect(p.do("POST", "/api/users/"+id+"/bindings", m{"roleId": rbac.RoleAdmin, "scope": m{"kind": "all"}}, nil, s), 403, "forbidden")
	p.expect(p.do("POST", "/api/users/"+id+"/bindings", m{"roleId": plat.ID, "scope": m{"kind": "all"}}, nil, s), 403, "forbidden")
	if p.rbac.SuperAdmins() != before {
		t.Fatalf("super admins %d -> %d", before, p.rbac.SuperAdmins())
	}
	// the Super admin still grants directly, and a direct holder grants what it holds directly
	p.expect(p.do("POST", "/api/users/"+id+"/bindings", m{"roleId": rbac.RoleViewer, "scope": m{"kind": "all"}}, nil, p.admin), 201, "")
}

func TestGroupGlobalPlusDirectAdminCannotGrantSuperAdmin(t *testing.T) {
	p := newProvWorld(t)
	plat, _ := p.rbac.CreateRole(nil, "Platform", globalPerms())
	p.expect(p.groupBinding("group:keycloak:owners", plat.ID, m{"kind": "all"}), 201, "")
	p.oidc.Groups["mallory"] = []string{"owners"}
	s, _ := p.oidcLogin("mallory")
	id := p.idOf(s)
	p.expect(p.do("POST", "/api/users/"+id+"/bindings", m{"roleId": rbac.RoleAdmin, "scope": m{"kind": "all"}}, nil, p.admin), 201, "")
	s, _ = p.oidcLogin("mallory")
	before := p.rbac.SuperAdmins()
	p.expect(p.do("POST", "/api/users/"+id+"/bindings", superAll(), nil, s), 403, "forbidden")
	if p.rbac.SuperAdmins() != before {
		t.Fatalf("super admins %d -> %d", before, p.rbac.SuperAdmins())
	}
}

// A group-bound role with rbac.manage may still make group bindings within what the actor holds, but not direct
// copies; growing a role that people hold directly counts direct permissions only.
func TestGroupHolderGroupBindingsOnly(t *testing.T) {
	p := newProvWorld(t)
	mgr, _ := p.rbac.CreateRole(nil, "Binder", []rbac.Perm{rbac.RBACManage, rbac.ServersView, rbac.UsersManage})
	p.expect(p.groupBinding("group:keycloak:binders", mgr.ID, m{"kind": "all"}), 201, "")
	p.oidc.Groups["bob"] = []string{"binders"}
	s, _ := p.oidcLogin("bob")
	id := p.idOf(s)
	p.expect(p.do("POST", "/api/users/"+id+"/bindings", m{"roleId": rbac.RoleViewer, "scope": m{"kind": "all"}}, nil, s), 403, "forbidden")
	sv, _ := p.rbac.CreateRole(nil, "Servers only", []rbac.Perm{rbac.ServersView})
	p.expect(p.do("POST", "/api/group-bindings", m{"subject": "group:keycloak:viewers", "roleId": sv.ID, "scope": m{"kind": "all"}}, nil, s), 201, "")
}

// P1: disabling is the way to keep a person out. A disabled account whose groups lapsed is not purged, so the next
// login does not make a fresh account.
func TestPurgeKeepsADisabledAccount(t *testing.T) {
	p := newProvWorld(t)
	p.oidc.NoRefresh = true
	p.expect(p.groupBinding("group:keycloak:ops", rbac.RoleAdmin, m{"kind": "all"}), 201, "")
	p.oidc.Groups["mallory"] = []string{"ops"}
	s, _ := p.oidcLogin("mallory")
	id := p.idOf(s)
	p.expect(p.do("PATCH", "/api/users/"+id, m{"disabled": true}, nil, p.admin), 200, "")
	p.advance(2 * time.Hour)
	old := time.Now().AddDate(0, 0, -31).UTC().Format("2006-01-02T15:04:05Z")
	p.st.DB.Exec(`UPDATE users SET created_at=? WHERE id=?`, old, id)
	p.srv.purgeWaiting()
	if r := p.do("GET", "/api/users/"+id, nil, nil, p.admin); r.Code != 200 {
		t.Fatalf("the disabled account was purged: %d", r.Code)
	}
	if s3, _ := p.oidcLogin("mallory"); s3 != "" {
		t.Fatal("a disabled person got a session")
	}
	if p.waitingCountOf(id) {
		t.Fatal("a disabled account counts as waiting")
	}
}

// P1: an account whose access comes from a group is not "waiting" because the groups lapsed (no refresh token).
func TestPurgeKeepsAPlainGroupMember(t *testing.T) {
	p := newProvWorld(t)
	p.oidc.NoRefresh = true
	p.expect(p.groupBinding("group:keycloak:ops", rbac.RoleAdmin, m{"kind": "all"}), 201, "")
	p.oidc.Groups["ann"] = []string{"ops"}
	s, _ := p.oidcLogin("ann")
	id := p.idOf(s)
	old := time.Now().AddDate(0, 0, -31).UTC().Format("2006-01-02T15:04:05Z")
	p.st.DB.Exec(`UPDATE users SET created_at=? WHERE id=?`, old, id)
	p.advance(2 * time.Hour)
	if n := p.srv.waitingCount(); n != 0 {
		t.Fatalf("waitingCount = %d for a member with access", n)
	}
	p.srv.purgeWaiting()
	p.expect(p.do("GET", "/api/users/"+id, nil, nil, p.admin), 200, "")
}

// P1: a pause of the provider (or an outage) does not make its people waiting.
func TestPurgeKeepsAccountsDuringAProviderPause(t *testing.T) {
	p := newProvWorld(t)
	p.expect(p.groupBinding("group:keycloak:ops", rbac.RoleAdmin, m{"kind": "all"}), 201, "")
	p.oidc.Groups["ann"] = []string{"ops"}
	s, _ := p.oidcLogin("ann")
	id := p.idOf(s)
	p.oidc.Groups["wait"] = nil
	ws, _ := p.oidcLogin("wait") // never had access: also kept while the provider is paused
	wid := p.idOf(ws)
	old := time.Now().AddDate(0, 0, -31).UTC().Format("2006-01-02T15:04:05Z")
	p.st.DB.Exec(`UPDATE users SET created_at=? WHERE id IN (?,?)`, old, id, wid)
	p.expect(p.do("PATCH", "/api/providers/keycloak", m{"enabled": false}, nil, p.admin), 200, "")
	p.srv.purgeWaiting()
	p.expect(p.do("PATCH", "/api/providers/keycloak", m{"enabled": true}, nil, p.admin), 200, "")
	p.expect(p.do("GET", "/api/users/"+id, nil, nil, p.admin), 200, "")
	p.expect(p.do("GET", "/api/users/"+wid, nil, nil, p.admin), 200, "")
	// back in service, the person who never had access is purged as before
	p.srv.purgeWaiting()
	p.expect(p.do("GET", "/api/users/"+wid, nil, nil, p.admin), 404, "")
	p.expect(p.do("GET", "/api/users/"+id, nil, nil, p.admin), 200, "")
}

// P1: a person who got access by a direct binding and lost it is not "never granted".
func TestPurgeKeepsWhoEverHadADirectGrant(t *testing.T) {
	p := newProvWorld(t)
	p.oidc.Groups["dan"] = nil
	s, _ := p.oidcLogin("dan")
	id := p.idOf(s)
	b := jm(t, p.expect(p.do("POST", "/api/users/"+id+"/bindings", m{"roleId": rbac.RoleViewer, "scope": m{"kind": "all"}}, nil, p.admin), 201, ""))
	p.expect(p.do("DELETE", "/api/bindings/"+itoa(int64(b["id"].(float64))), nil, nil, p.admin), 204, "")
	old := time.Now().AddDate(0, 0, -31).UTC().Format("2006-01-02T15:04:05Z")
	p.st.DB.Exec(`UPDATE users SET created_at=? WHERE id=?`, old, id)
	p.srv.purgeWaiting()
	p.expect(p.do("GET", "/api/users/"+id, nil, nil, p.admin), 200, "")
}

// waitingCountOf says whether the account is among those counted as waiting: only the count is public, so the
// number is compared with and without it.
func (p *provWorld) waitingCountOf(id string) bool {
	p.t.Helper()
	with := p.srv.waitingCount()
	p.st.DB.Exec(`UPDATE users SET ever_granted=1 WHERE id=?`, id)
	without := p.srv.waitingCount()
	return with != without
}

// m2: an iss in the authorization response that is not the configured issuer is refused, advertised or not.
func TestWrongIssIsRefusedWhenNotAdvertised(t *testing.T) {
	p := newProvWorld(t)
	st := p.rawGet("/api/auth/start?provider=keycloak", "")
	u, _ := url.Parse(st.H.Get("Location"))
	flow := &http.Cookie{Name: idp.CookieName, Value: cookieNamed(st, idp.CookieName)}
	code := p.oidc.Authorize(t, u.String(), "iss")
	r := p.rawGet("/api/auth/callback/keycloak?code="+code+"&iss="+url.QueryEscape("https://evil.example")+"&state="+url.QueryEscape(u.Query().Get("state")), "", flow)
	if cookieNamed(r, CookieName) != "" {
		t.Fatal("a response with a foreign iss made a session")
	}
	// the configured issuer is fine
	st = p.rawGet("/api/auth/start?provider=keycloak", "")
	u, _ = url.Parse(st.H.Get("Location"))
	flow = &http.Cookie{Name: idp.CookieName, Value: cookieNamed(st, idp.CookieName)}
	code = p.oidc.Authorize(t, u.String(), "iss2")
	r = p.rawGet("/api/auth/callback/keycloak?code="+code+"&iss="+url.QueryEscape(p.oidc.URL)+"&state="+url.QueryEscape(u.Query().Get("state")), "", flow)
	if cookieNamed(r, CookieName) == "" {
		t.Fatalf("the configured iss was refused: %s", r.H.Get("Location"))
	}
}

// m4: switching a provider on makes its group bindings apply again, so it needs the same ceiling as a change of
// identity: an auth.manage-only actor cannot do it.
func TestEnablingAProviderRunsTheGrantCeiling(t *testing.T) {
	p := newProvWorld(t)
	am := p.custom("authman", "Auth manager", []rbac.Perm{rbac.AuthManage})
	p.expect(p.groupBinding("group:keycloak:ops", rbac.RoleAdmin, m{"kind": "all"}), 201, "")
	p.expect(p.do("PATCH", "/api/providers/keycloak", m{"enabled": false}, nil, p.admin), 200, "")
	p.expect(p.do("PATCH", "/api/providers/keycloak", m{"enabled": true}, nil, am), 403, "forbidden")
	p.expect(p.do("PATCH", "/api/providers/keycloak", m{"enabled": true}, nil, p.admin), 200, "")
	// disabling needs no ceiling, a rename needs none
	p.expect(p.do("PATCH", "/api/providers/keycloak", m{"name": "KC"}, nil, am), 200, "")
	p.expect(p.do("PATCH", "/api/providers/keycloak", m{"enabled": false}, nil, am), 200, "")
}

// m4: deleting a provider disables its accounts, so setting it up again under the same id (Discord) does not bring
// back their direct bindings; enabling an account again is an explicit step.
func TestDeletedProviderDisablesItsAccounts(t *testing.T) {
	p := newProvWorld(t)
	p.disc.Members["2222222222"] = true
	s, _ := p.discordLogin("2222222222")
	if s == "" {
		t.Fatal("no discord login")
	}
	id := p.idOf(s)
	p.expect(p.do("POST", "/api/users/"+id+"/bindings", m{"roleId": rbac.RoleAdmin, "scope": m{"kind": "all"}}, nil, p.admin), 201, "")
	p.expect(p.do("DELETE", "/api/providers/discord", nil, nil, p.admin), 204, "")
	p.expect(p.do("POST", "/api/providers", m{"kind": "discord", "name": "Discord", "clientId": p.disc.ClientID, "clientSecret": p.disc.Secret, "guildId": p.disc.GuildID}, nil, p.admin), 201, "")
	p.expect(p.do("PATCH", "/api/providers/discord", m{"enabled": true}, nil, p.admin), 200, "")
	if s2, loc := p.discordLogin("2222222222"); s2 != "" {
		t.Fatalf("the old account logged in after the provider was set up again: %s", loc)
	}
	p.expect(p.do("GET", "/api/servers", nil, nil, s), 401, "")
	// the admin enables it on purpose
	p.expect(p.do("PATCH", "/api/users/"+id, m{"disabled": false}, nil, p.admin), 200, "")
	if s3, _ := p.discordLogin("2222222222"); s3 == "" {
		t.Fatal("an enabled account could not log in")
	}
}
