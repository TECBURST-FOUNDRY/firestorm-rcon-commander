// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/auth"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

// Review of #91 (1): an upload that leaves out a provider of the UI or the file deletes it, which disables every
// account linked to it: the uploader must be allowed to manage each of them, as for DELETE /api/providers/{id}.
func TestUploadCannotDeleteAProviderOfAStrongerAccount(t *testing.T) {
	e := setup(t)
	e.login()
	os.MkdirAll(filepath.Join(e.srv.d.Config.DataDir, "secrets"), 0o700)
	os.WriteFile(filepath.Join(e.srv.d.Config.DataDir, "secrets", "kc.secret"), []byte("s\n"), 0o600)
	withProvider := "version: 1\nproviders:\n  - id: kc\n    kind: oidc\n    name: KC\n    issuer: https://a.example\n    clientId: c\n    clientSecretFile: secrets/kc.secret\n"
	// the host file (no actor) is unrestricted
	if _, ps, err := e.srv.d.Config.Set([]byte(withProvider), nil, false); err != nil || len(ps) != 0 {
		t.Fatalf("%v %v", err, ps)
	}
	u, _, err := e.au.ProviderUser("kc", "subject-1", "Pat")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.rbac.AddBinding(rbac.RoleSuperAdmin, rbac.UserSubject(u.ID), rbac.AllScope); err != nil {
		t.Fatal(err)
	}
	authman := e.authAdmin("authman") // auth.manage only
	if e.rbac.MayManage(e.srv.d.RBAC.Principal(e.userIDByName("authman"), "authman"), u.ID) {
		t.Fatal("setup: authman may manage the Super admin")
	}
	r := e.putConfig(authman, "version: 1\n")
	if r.Code != 422 || !hasCode(problemsOf(t, r), "forbidden_grant") {
		t.Fatalf("upload that deletes the provider: %d %s", r.Code, r.Body)
	}
	if got, _ := e.au.UserByID(u.ID); got.Disabled {
		t.Fatal("the stronger provider account was disabled")
	}
	if _, ok := e.srv.d.IDP.Get("kc"); !ok {
		t.Fatal("the provider is gone")
	}
}

// Review of #91 (1): the same for a provider made in the UI, adopted by one upload and dropped by the next.
func TestUploadCannotDropAnAdoptedUIProviderOfAStrongerAccount(t *testing.T) {
	p := newProvWorld(t)
	p.oidcLogin("sub-1")
	pu, _ := p.au.FindProviderUser("keycloak", "sub-1")
	if _, err := p.rbac.AddBinding(rbac.RoleSuperAdmin, rbac.UserSubject(pu.ID), rbac.AllScope); err != nil {
		t.Fatal(err)
	}
	authman := p.custom("authman", "Auth manager", []rbac.Perm{rbac.AuthManage})
	p.expect(p.do("DELETE", "/api/providers/keycloak", nil, nil, authman), 403, "forbidden")
	os.MkdirAll(filepath.Join(p.srv.d.Config.DataDir, "secrets"), 0o700)
	os.WriteFile(filepath.Join(p.srv.d.Config.DataDir, "secrets", "keycloak.secret"), []byte(p.oidc.Secret+"\n"), 0o600)
	adopt := "version: 1\nproviders:\n  - id: keycloak\n    kind: oidc\n    name: Keycloak\n    enabled: true\n    adopt: true\n    issuer: " + p.oidc.URL + "\n    clientId: " + p.oidc.ClientID + "\n    scopes: [openid, profile, email]\n    clientSecretFile: secrets/keycloak.secret\n"
	p.expect(p.do("PUT", "/api/config", map[string]string{"content": adopt}, nil, authman), 200, "") // the file owns it now
	r := p.do("PUT", "/api/config", map[string]string{"content": "version: 1\n"}, nil, authman)
	if r.Code == 200 {
		t.Fatalf("the drop was accepted: %s", r.Body)
	}
	if u, _ := p.au.UserByID(pu.ID); u.Disabled {
		t.Fatal("the stronger account was disabled")
	}
	if _, ok := p.srv.d.IDP.Get("keycloak"); !ok {
		t.Fatal("the provider is gone")
	}
}

// Review of #91 (3): re-enabling a disabled account brings access back and needs a fresh check.
func TestReenablingAnAccountNeedsAFreshCheck(t *testing.T) {
	e := setup(t)
	clock := e.skewClock()
	admin := e.login()
	e.newUser("old", rbac.RoleSuperAdmin, rbac.AllScope)
	id := e.userIDByName("old")
	e.expect(e.do("PATCH", "/api/users/"+id, map[string]any{"disabled": true}, nil, admin), 200, "")
	clock.add(auth.FreshTTL + time.Minute)
	e.expect(e.do("PATCH", "/api/users/"+id, map[string]any{"disabled": false}, nil, admin), 428, "reauth_required")
	if u, _ := e.au.UserByID(id); !u.Disabled {
		t.Fatal("the account was enabled without a fresh check")
	}
	e.reauthPassword(admin, e.pw)
	e.expect(e.do("PATCH", "/api/users/"+id, map[string]any{"disabled": false}, nil, admin), 200, "")
}

// Review of #91 (4): taking the binding of an API token takes access from its owner: the owner's MayManage counts.
func TestRemoveBindingOfATokenChecksItsOwner(t *testing.T) {
	e := setup(t)
	admin := e.login()
	e.expect(e.do("POST", "/api/tokens", map[string]any{"name": "ci", "bindings": []any{bind(rbac.RoleViewer, rbac.AllScope)}}, nil, admin), 201, "")
	role, _ := e.rbac.CreateRole(nil, "Binder", []rbac.Perm{rbac.RBACManage, rbac.ServersView})
	e.newUser("binder", rbac.RoleViewer, rbac.AllScope)
	e.rbac.AddBinding(role.ID, rbac.UserSubject(e.userIDByName("binder")), rbac.AllScope)
	binder := e.loginAs("binder", "a-long-enough-pass")
	var tokBinding int64
	for _, b := range e.rbac.Bindings() {
		if strings.HasPrefix(b.Subject, rbac.TokenPrefix) {
			tokBinding = b.ID
		}
	}
	if tokBinding == 0 {
		t.Fatal("no token binding")
	}
	e.expect(e.do("DELETE", "/api/bindings/"+itoa(tokBinding), nil, nil, binder), 403, "forbidden")
	if !e.tokenBindingExists(tokBinding) {
		t.Fatal("the binding was removed")
	}
}

func (e *testEnv) tokenBindingExists(id int64) bool {
	for _, b := range e.rbac.Bindings() {
		if b.ID == id {
			return true
		}
	}
	return false
}

// Review of #91 (5): for a caller who does not see every server, a hidden existing server id and a missing one answer
// alike, whatever else is wrong in the request (here an unknown role, then a role no token may hold).
func TestTokenFormTellsNothingAboutHiddenServers(t *testing.T) {
	e := setup(t)
	admin := e.login()
	hidden := e.addNamed(admin, "Hidden", nil)
	seen := e.addNamed(admin, "Seen", nil)
	scoped := e.newUser("scoped", rbac.RoleViewer, rbac.Scope{Kind: rbac.ScopeServers, Servers: []string{seen}})
	mk := func(role, id string) map[string]any {
		return map[string]any{"name": "t", "bindings": []any{bind(role, rbac.Scope{Kind: rbac.ScopeServers, Servers: []string{id}})}}
	}
	for _, role := range []string{"no-such-role", rbac.RoleViewer, rbac.RoleSuperAdmin, rbac.RoleAdmin} {
		a := e.do("POST", "/api/tokens", mk(role, hidden), nil, scoped)
		b := e.do("POST", "/api/tokens", mk(role, "nope"), nil, scoped)
		if a.Code != b.Code || string(a.Body) != string(b.Body) {
			t.Errorf("role %q: hidden %d %s / missing %d %s", role, a.Code, a.Body, b.Code, b.Body)
		}
	}
	// a second binding does not change it either
	two := func(id string) map[string]any {
		return map[string]any{"name": "t", "bindings": []any{bind("no-such-role", rbac.AllScope), bind(rbac.RoleViewer, rbac.Scope{Kind: rbac.ScopeServers, Servers: []string{id}})}}
	}
	a, b := e.do("POST", "/api/tokens", two(hidden), nil, scoped), e.do("POST", "/api/tokens", two("nope"), nil, scoped)
	if a.Code != b.Code || string(a.Body) != string(b.Body) {
		t.Errorf("two bindings: hidden %d %s / missing %d %s", a.Code, a.Body, b.Code, b.Body)
	}
}

// Review of #91 (8): a database that does not answer while the 428 is made is 503, not "a provider account".
func TestReauthRequiredAnswers503WhenTheDatabaseFails(t *testing.T) {
	e := setup(t)
	clock := e.skewClock()
	admin := e.login()
	clock.add(auth.FreshTTL + time.Minute)
	storetest.Fail(t, e.st, func(q string) bool { return q == `SELECT provider FROM users WHERE id=?` })
	r := e.do("POST", "/api/users", map[string]any{"username": "carol"}, nil, admin)
	if r.Code != 503 {
		t.Fatalf("stale session, provider lookup fails: %d %s", r.Code, r.Body)
	}
}

// Review of #91 (6): the account of the first-run setup is break-glass whatever its name, but only the account
// called admin is exempt from a role's two-factor requirement.
func TestSetupAccountOfAnotherNameIsNotExemptFromRequiredTwoFactor(t *testing.T) {
	e, code := freshInstall(t)
	e.expect(e.do("POST", "/api/setup", m{"code": code, "username": "boss", "password": "a-long-enough-pass"}, nil, ""), 204, "")
	if err := e.rbac.SetRequireTwoFactor(nil, rbac.RoleSuperAdmin, true); err != nil {
		t.Fatal(err)
	}
	boss := e.userIDByName("boss")
	if !e.au.IsBreakGlass(boss) {
		t.Fatal("setup: the setup account is not break-glass")
	}
	if !e.srv.twoFactorRequired(boss) {
		t.Fatal("the setup account called boss is exempt from the required second factor")
	}
}

// Review of #91 (7): a trusted proxy that says the browser came over plain http decides, even on the public host
// name; without the header the public URL's host counts.
func TestSecureFollowsTheTrustedProxyHeader(t *testing.T) {
	e := setup(t, proxied)
	e.idp.PublicURL = "https://panel.example.org"
	mk := func(remote, proto string) bool {
		r := httptest.NewRequest("GET", "http://panel.example.org/", nil)
		r.RemoteAddr = remote
		if proto != "" {
			r.Header.Set("X-Forwarded-Proto", proto)
		}
		return e.srv.secure(r)
	}
	if mk("127.0.0.1:5555", "http") {
		t.Error("a trusted proxy says http: the public host name overruled it")
	}
	if !mk("127.0.0.1:5555", "https") {
		t.Error("a trusted proxy says https: not secure")
	}
	if !mk("127.0.0.1:5555", "") {
		t.Error("no header: the public URL's host should count")
	}
	if !mk("203.0.113.9:5555", "http") {
		t.Error("an untrusted peer's header must not count; the public host does")
	}
}

// Review of #91 (11): an upload that adopts a group binding grants it again: it may not grant more than the actor holds.
func TestUploadCannotAdoptAGroupBindingThatGrantsMoreThanItHolds(t *testing.T) {
	p := newProvWorld(t)
	p.expect(p.groupBinding("group:keycloak:team", rbac.RoleAdmin, m{"kind": "all"}), 201, "")
	actor := p.custom("binder", "Binder", []rbac.Perm{rbac.AuthManage, rbac.RBACManage, rbac.ServersView})
	r := p.do("PUT", "/api/config", map[string]string{"content": "version: 1\nbindings:\n  - role: Admin\n    group: keycloak:team\n    scope: {kind: all}\n    adopt: true\n"}, nil, actor)
	if r.Code != 422 || !hasCode(problemsOf(t, r), "forbidden_grant") {
		t.Fatalf("adopting an Admin group binding: %d %s", r.Code, r.Body)
	}
}
