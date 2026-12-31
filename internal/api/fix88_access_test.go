// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/audit"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/auth"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/bans"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/fleet"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/history"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/idp"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/idp/idptest"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/instance"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/privacy"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/updates"
)

// Item 8: a new issuer needs a new client secret in the same request, so the stored secret is never sent to it.
func TestIssuerChangeNeedsANewClientSecret(t *testing.T) {
	p := newProvWorld(t)
	p.expect(p.do("POST", "/api/providers", m{"id": "corp", "kind": "oidc", "name": "Corp", "issuer": p.oidc.URL, "clientId": p.oidc.ClientID, "clientSecret": p.oidc.Secret}, nil, p.admin), 201, "")
	other := idptest.NewOIDC(t)
	body := string(p.do("PATCH", "/api/providers/corp", m{"issuer": other.URL}, nil, p.admin).Body)
	if !strings.Contains(body, "bad_request") || !strings.Contains(body, "clientSecret") {
		t.Fatalf("a new issuer without a secret: %s", body)
	}
	if r := p.do("PATCH", "/api/providers/corp", m{"issuer": other.URL}, nil, p.admin); r.Code != 400 {
		t.Fatalf("status %d", r.Code)
	}
	// the same issuer written again (the form sends every field) is no change
	p.expect(p.do("PATCH", "/api/providers/corp", m{"issuer": p.oidc.URL, "name": "Corp 2"}, nil, p.admin), 200, "")
	// with a new secret it goes through
	p.expect(p.do("PATCH", "/api/providers/corp", m{"issuer": other.URL, "clientSecret": other.Secret}, nil, p.admin), 200, "")
}

// groupHolder logs in a provider user ("op") whose rights are two group-bound roles that together hold every
// permission (neither alone is the Super admin set, so both may be bound to a group).
func (p *provWorld) groupHolder() (id, session string) {
	p.t.Helper()
	all := allPerms()
	a, err := p.rbac.CreateRole(nil, "Nearly", all[:len(all)-1])
	if err != nil {
		p.t.Fatal(err)
	}
	b, err := p.rbac.CreateRole(nil, "Rest", all[len(all)-1:])
	if err != nil {
		p.t.Fatal(err)
	}
	p.oidc.Groups["op"] = []string{"ops"}
	p.expect(p.groupBinding("group:keycloak:ops", a.ID, m{"kind": "all"}), 201, "")
	p.expect(p.groupBinding("group:keycloak:ops", b.ID, m{"kind": "all"}), 201, "")
	session, _ = p.oidcLogin("op")
	return p.idOf(session), session
}

// Item 7: rights that come from a provider group never manage an account with a direct binding, least of all a
// Super admin: reset link, two-factor reset, disable and delete are all refused.
func TestGroupRightsDoNotManageAnAccountWithDirectBindings(t *testing.T) {
	p := newProvWorld(t)
	_, op := p.groupHolder()
	if !strings.Contains(string(p.do("GET", "/api/auth/me", nil, nil, op).Body), "rbac.manage") {
		t.Fatal("the group holder has no rights: the test proves nothing")
	}
	owner := p.userID("admin") // the owner: a direct Super admin
	p.expect(p.do("POST", "/api/users/"+owner+"/invite", nil, nil, op), 403, "forbidden")
	p.expect(p.do("DELETE", "/api/users/"+owner+"/two-factor", nil, nil, op), 403, "forbidden")
	p.expect(p.do("PATCH", "/api/users/"+owner, m{"disabled": true}, nil, op), 403, "forbidden")
	p.expect(p.do("DELETE", "/api/users/"+owner, nil, nil, op), 403, "forbidden")
	// a lesser account with a direct binding is the same: the group never authorises a direct grant
	mod, _ := p.invite(p.admin, "modest", modBinding("eu"))
	p.expect(p.do("POST", "/api/users/"+mod+"/invite", nil, nil, op), 403, "forbidden")
	p.expect(p.do("PATCH", "/api/users/"+mod, m{"disabled": true}, nil, op), 403, "forbidden")
	// the owner is untouched and still manages everyone
	p.expect(p.do("POST", "/api/users/"+mod+"/invite", nil, nil, p.admin), 201, "")
	p.expect(p.do("PATCH", "/api/users/"+mod, m{"disabled": true}, nil, p.admin), 200, "")
	p.expect(p.do("DELETE", "/api/users/"+mod, nil, nil, p.admin), 204, "")
}

func allPerms() []rbac.Perm {
	var all []rbac.Perm
	for _, c := range rbac.Catalogue {
		all = append(all, c.Perm)
	}
	return all
}

func (w *world) boundRoles(user string) []string {
	w.t.Helper()
	var out []string
	for _, b := range jm(w.t, w.do("GET", "/api/users/"+w.userID(user), nil, nil, w.admin))["bindings"].([]any) {
		out = append(out, b.(m)["roleId"].(string))
	}
	return out
}

const opsFile = "version: 1\nbindings:\n  - role: Ops\n    user: bob\n    scope: {kind: all}\n"

// Item 6: a UI role a name of the file resolved to stays pinned to it: renaming another role onto that name does
// not move the file's binding to the other role.
func TestRenamedUIRoleDoesNotTakeOverAFileBinding(t *testing.T) {
	w := newWorld(t)
	weak := w.mustRole("Ops", rbac.ServersView)
	strong := w.mustRole("Everything", allPerms()...)
	w.newUser("bob", "", rbac.AllScope)
	m, _ := w.hostFile(t, opsFile)
	if got := w.boundRoles("bob"); len(got) != 1 || got[0] != weak {
		t.Fatalf("bob after the first apply: %v", got)
	}
	w.expect(w.do("PATCH", "/api/roles/"+weak, map[string]any{"name": "Ops old"}, nil, w.admin), 200, "")
	w.expect(w.do("PATCH", "/api/roles/"+strong, map[string]any{"name": "Ops"}, nil, w.admin), 200, "")
	if st := m.Reload("SIGHUP", nil, false); st.Error != nil {
		t.Fatalf("reload: %s", problemMessages(st.Error.Problems))
	}
	if got := w.boundRoles("bob"); len(got) != 1 || got[0] != weak {
		t.Fatalf("the file's binding moved to the renamed role: %v (strong %s)", got, strong)
	}
}

// Item 6: renaming a role needs everything the role grants: a manager of roles who does not hold it cannot hand
// the powerful role a name that a file binding uses.
func TestRenameOfAStrongRoleNeedsItsPermissions(t *testing.T) {
	w := newWorld(t)
	strong := w.mustRole("Everything", allPerms()...)
	mal := w.custom("mallory", "Role manager", []rbac.Perm{rbac.RBACManage, rbac.ServersView})
	w.expect(w.do("PATCH", "/api/roles/"+strong, map[string]any{"name": "Quiet"}, nil, mal), 403, "forbidden")
	w.expect(w.do("PATCH", "/api/roles/"+strong, map[string]any{"name": "Quiet"}, nil, w.admin), 200, "")
}

// refusedHostFile points the host's file at content that cannot be applied (it names a role that does not exist
// yet), so no pin is made: what it names still counts, because it may be applied the moment it is fixed.
func (w *world) refusedHostFile(t *testing.T, content string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "commander.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	m := w.srv.d.Config
	m.FlagPath = path
	if st := m.Reload("start", nil, false); st.Error == nil {
		t.Fatal("the file was applied: the test needs a file that is refused")
	}
}

// the file binds the person bob to a role "Ops", and names a role that does not exist, so it is refused as a whole
const opsRefusedFile = "version: 1\nbindings:\n  - role: Ops\n    user: bob\n    scope: {kind: all}\n  - role: Nope\n    user: bob\n    scope: {kind: all}\n"

func waitingBinding(t *testing.T, r resp) {
	t.Helper()
	if r.Code != 403 || !strings.Contains(string(r.Body), "waiting_binding") {
		t.Fatalf("want 403 waiting_binding, got %d %s", r.Code, r.Body)
	}
}

// Item 6 and round 2, point 6: a rename from or onto a name the file uses needs the grant ceiling of every binding of
// that name (the hand-over check of patchRole, not only the rbac check of UpdateRole).
func TestRenameOfARoleTheFileUsesNeedsTheCeilingOfItsBindings(t *testing.T) {
	p := newProvWorld(t)
	p.newUser("bob", "", rbac.AllScope)
	p.refusedHostFile(t, opsRefusedFile)
	_, op := p.groupHolder() // holds everything, but only through groups: a file binding for a person is direct
	onto := p.mustRole("Helper", rbac.ServersView)
	waitingBinding(t, p.do("PATCH", "/api/roles/"+onto, m{"name": "Ops"}, nil, op)) // onto a name the file uses
	p.expect(p.do("PATCH", "/api/roles/"+onto, m{"name": "Ops"}, nil, p.admin), 200, "")
	waitingBinding(t, p.do("PATCH", "/api/roles/"+onto, m{"name": "Other"}, nil, op)) // from it
	p.expect(p.do("PATCH", "/api/roles/"+onto, m{"name": "Other"}, nil, p.admin), 200, "")
}

// Round 2, point 6: a role made with a name the file's bindings use is handed those bindings at the next apply.
func TestCreateOfARoleTheFileUsesNeedsTheCeilingOfItsBindings(t *testing.T) {
	p := newProvWorld(t)
	p.newUser("bob", "", rbac.AllScope)
	p.refusedHostFile(t, opsRefusedFile)
	_, op := p.groupHolder()
	body := m{"name": "Ops", "permissions": []string{"servers.view"}}
	waitingBinding(t, p.do("POST", "/api/roles", body, nil, op))
	p.expect(p.do("POST", "/api/roles", m{"name": "Unrelated", "permissions": []string{"servers.view"}}, nil, op), 201, "")
	p.expect(p.do("POST", "/api/roles", body, nil, p.admin), 201, "")
}

// Round 2, point 6: nor do the permissions of such a role grow without that ceiling.
func TestGrowingARoleTheFileUsesNeedsTheCeilingOfItsBindings(t *testing.T) {
	p := newProvWorld(t)
	p.newUser("bob", "", rbac.AllScope)
	ops := p.mustRole("Ops", rbac.ServersView)
	p.refusedHostFile(t, opsRefusedFile)
	_, op := p.groupHolder()
	waitingBinding(t, p.do("PATCH", "/api/roles/"+ops, m{"permissions": []string{"servers.view", "log.view"}}, nil, op))
	// less is no growth
	p.expect(p.do("PATCH", "/api/roles/"+ops, m{"permissions": []string{"servers.view"}}, nil, op), 200, "")
	p.expect(p.do("PATCH", "/api/roles/"+ops, m{"permissions": []string{"servers.view", "log.view"}}, nil, p.admin), 200, "")
}

// Round 2, point 6: a rename that also changes the permissions is judged with the resulting permissions, not the old.
func TestRenameWithNewPermissionsIsJudgedWithTheResultingPermissions(t *testing.T) {
	p := newProvWorld(t)
	p.newUser("bob", "", rbac.AllScope)
	p.refusedHostFile(t, opsRefusedFile)
	opID, _ := p.groupHolder()
	direct := p.mustRole("Direct", rbac.ServersView)
	if _, err := p.rbac.AddBinding(direct, rbac.UserSubject(opID), rbac.AllScope); err != nil { // the binding ends op's session
		t.Fatal(err)
	}
	op, _ := p.oidcLogin("op")
	helper := p.mustRole("Helper", rbac.ServersView)
	// the direct grant covers what the role holds now, so the old permissions would pass; the new ones do not
	waitingBinding(t, p.do("PATCH", "/api/roles/"+helper, m{"name": "Ops", "permissions": []string{"servers.view", "log.view"}}, nil, op))
	p.expect(p.do("PATCH", "/api/roles/"+helper, m{"name": "Ops"}, nil, op), 200, "")
}

// freshProviderInstall is a first start (setup code on disk, no account) that already has a login provider.
func freshProviderInstall(t *testing.T) (*provWorld, string) {
	return providerInstall(t, nil)
}

// providerInstall is freshProviderInstall that first runs seed against an earlier start of the same database (an
// install of an older version: it already has accounts when this start opens the setup, or not).
func providerInstall(t *testing.T, seed func(*auth.Service)) (*provWorld, string) {
	t.Helper()
	dir := t.TempDir()
	st, err := storetest.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if seed != nil {
		au0, _, err := auth.NewWithOptions(st, dir, auth.Options{Setup: true, Cost: bcrypt.MinCost})
		if err != nil {
			t.Fatal(err)
		}
		seed(au0)
	}
	au, _, err := auth.NewWithOptions(st, dir, auth.Options{Setup: true, Cost: bcrypt.MinCost})
	if err != nil {
		t.Fatal(err)
	}
	au.Cost = bcrypt.MinCost
	bs, _ := bans.New(st)
	hs, _ := history.New(st)
	t.Cleanup(hs.Close)
	fl := fleet.New(st, testBox(t, dir), instance.Deps{Bans: bs, History: hs, NoJitter: true})
	fl.Load(t.Context())
	t.Cleanup(fl.Shutdown)
	rb, _ := rbac.New(st)
	box, err := idp.NewBox(dir)
	if err != nil {
		t.Fatal(err)
	}
	ip, err := idp.New(st, box, "")
	if err != nil {
		t.Fatal(err)
	}
	srv := newServer(Deps{Auth: au, Fleet: fl, Bans: bs, History: hs, Updates: updates.New("http://127.0.0.1:1", fl), Version: "test",
		RBAC: rb, Audit: audit.New(st), Keys: privacy.NewKeyerFromSecret("t"), IDP: ip})
	ts := httptest.NewServer(srv.securityHeaders(srv))
	t.Cleanup(ts.Close)
	ip.PublicURL = ts.URL
	e := &testEnv{t: t, ts: ts, au: au, rbac: rb, audit: audit.New(st), srv: srv, st: st, idp: ip, cl: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	o := idptest.NewOIDC(t)
	name, issuer, cid, scopes, on := "Keycloak", o.URL, o.ClientID, []string{"openid", "profile", "email"}, true
	if _, err := ip.Create(idp.Input{ID: "keycloak", Kind: idp.KindOIDC, Name: &name, Issuer: &issuer, ClientID: &cid, ClientSecret: o.Secret, Scopes: &scopes}); err != nil {
		t.Fatal(err)
	}
	if _, err := ip.Update("keycloak", idp.Input{Enabled: &on}); err != nil {
		t.Fatal(err)
	}
	code := ""
	if b, err := os.ReadFile(au.SetupPath()); err == nil {
		code = strings.TrimSpace(string(b))
	} else if seed == nil {
		t.Fatal(err)
	}
	return &provWorld{world: &world{testEnv: e}, oidc: o, clock: time.Now(), logs: &bytes.Buffer{}}, code
}

// Item 3: a login through a provider before the first-run setup makes no account and does not close the setup.
func TestProviderLoginBeforeSetupDoesNotCloseTheSetup(t *testing.T) {
	p, code := freshProviderInstall(t)
	p.expect(p.do("GET", "/api/setup", nil, nil, ""), 200, "")
	st := p.rawGet("/api/auth/start?provider=keycloak", "")
	if st.Code != 302 || st.H.Get("Location") != "/login?error=setup_open" {
		t.Fatalf("start: %d %v", st.Code, st.H)
	}
	if s, loc, _ := p.visit("keycloak", func(a string) string { return p.oidc.Authorize(t, a, "someone") }); s != "" || !strings.HasPrefix(loc, "/login?error=") {
		t.Fatalf("a provider login while the setup is open: %q %q", s, loc)
	}
	// even a callback whose flow began before: no account, no session
	if us, _ := p.au.ListUsers(); len(us) != 0 {
		t.Fatalf("an account was made: %v", us)
	}
	p.expect(p.do("GET", "/api/setup", nil, nil, ""), 200, "")
	p.expect(p.do("POST", "/api/setup", m{"code": code, "username": "boss", "password": "a-long-enough-pass"}, nil, ""), 204, "")
	// once the owner exists, the provider works
	if s, _ := p.oidcLogin("someone"); s == "" {
		t.Fatal("no provider login after the setup")
	}
}

// Round 2, point 1: the setup is open only while there is no user at all. An install of an older version that has
// only provider accounts starts with the setup closed and works as before the update.
func TestInstallWithOnlyProviderAccountsStartsClosedAndWorks(t *testing.T) {
	p, _ := providerInstall(t, func(au *auth.Service) {
		if _, _, err := au.ProviderUser("keycloak", "sub-old", "Old"); err != nil {
			t.Fatal(err)
		}
	})
	if p.au.SetupOpen() {
		t.Fatal("the setup is open on an install that has an account")
	}
	if _, err := os.Stat(p.au.SetupPath()); err == nil {
		t.Fatal("a setup code was left on disk")
	}
	p.expect(p.do("GET", "/api/setup", nil, nil, ""), 404, "")
	if s, loc := p.oidcLogin("sub-old"); s == "" {
		t.Fatalf("the existing provider account cannot log in: %q", loc)
	}
	if s, loc := p.oidcLogin("sub-new"); s == "" {
		t.Fatalf("a new provider account cannot be made: %q", loc)
	}
}

// Round 2, point 1: on a fresh install a provider login is refused at the start and at the callback of a flow that
// began earlier; no account appears, and the setup still works afterwards.
func TestFreshInstallRefusesTheProviderCallbackWhileTheSetupIsOpen(t *testing.T) {
	p, code := freshProviderInstall(t)
	// a flow that is alive (it began before the setup was open, or was made by hand): the callback must still refuse
	authURL, fl, err := p.idp.Start("keycloak", "", "client-1")
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(authURL)
	c := p.oidc.Authorize(t, authURL, "someone")
	cb := p.rawGet("/api/auth/callback/keycloak?code="+url.QueryEscape(c)+"&state="+url.QueryEscape(u.Query().Get("state")), "", &http.Cookie{Name: idp.CookieName, Value: fl.ID})
	if cb.Code != 302 || cb.H.Get("Location") != "/login?error=setup_open" || cookieNamed(cb, CookieName) != "" {
		t.Fatalf("callback: %d %q %v", cb.Code, cb.H.Get("Location"), cb.H.Values("Set-Cookie"))
	}
	st := p.rawGet("/api/auth/start?provider=keycloak", "")
	if st.H.Get("Location") != "/login?error=setup_open" {
		t.Fatalf("start: %d %v", st.Code, st.H)
	}
	if us, _ := p.au.ListUsers(); len(us) != 0 {
		t.Fatalf("an account was made: %v", us)
	}
	p.expect(p.do("POST", "/api/setup", m{"code": code, "username": "boss", "password": "a-long-enough-pass"}, nil, ""), 204, "")
	if s, _ := p.oidcLogin("someone"); s == "" {
		t.Fatal("no provider login after the setup")
	}
}

func (w *world) tokenRevoked(id string) bool {
	w.t.Helper()
	tok, ok, err := w.au.TokenByID(id)
	if err != nil || !ok {
		w.t.Fatalf("token %s: %v %v", id, ok, err)
	}
	return !tok.RevokedAt.IsZero()
}

// Item 2: an API token does not outlive a password change, a reset by link or a two-factor reset of its owner.
func TestTokensEndWithAPasswordOrTwoFactorReset(t *testing.T) {
	w := newWorld(t)
	// the person's own password change: the answer says how many tokens ended
	ann := w.newUser("ann", rbac.RoleModerator, rbac.AllScope)
	t1, t2 := w.mkToken(ann, "ci", bind(rbac.RoleModerator, rbac.AllScope)), w.mkToken(ann, "ci2", bind(rbac.RoleModerator, rbac.AllScope))
	other := w.mkToken(w.admin, "admins-own", bind(rbac.RoleModerator, rbac.AllScope))
	r := w.expect(w.do("POST", "/api/auth/password", m{"current": "a-long-enough-pass", "next": "a-new-long-pass-1"}, nil, ann), 200, "")
	if n := jm(t, r)["revokedTokens"]; n != float64(2) {
		t.Fatalf("answer: %s", r.Body)
	}
	if !w.tokenRevoked(t1.ID) || !w.tokenRevoked(t2.ID) || w.tokenRevoked(other.ID) {
		t.Fatal("the tokens of the person (and only theirs) end with their password change")
	}
	w.expect(w.do("GET", "/api/servers", nil, bearer(t1.Secret), ""), 401, "")
	// an administrator resets the second factor
	ben := w.newUser("ben", rbac.RoleModerator, rbac.AllScope)
	bt := w.mkToken(ben, "ci", bind(rbac.RoleModerator, rbac.AllScope))
	w.enrolTOTP(ben)
	w.expect(w.do("DELETE", "/api/users/"+w.userID("ben")+"/two-factor", nil, nil, w.admin), 204, "")
	if !w.tokenRevoked(bt.ID) {
		t.Fatal("the token survived the two-factor reset")
	}
	// a reset by link
	carl := w.newUser("carl", rbac.RoleModerator, rbac.AllScope)
	ct := w.mkToken(carl, "ci", bind(rbac.RoleModerator, rbac.AllScope))
	inv := jm(t, w.expect(w.do("POST", "/api/users/"+w.userID("carl")+"/invite", nil, nil, w.admin), 201, ""))["token"].(string)
	if _, r := w.accept(inv, "a-reset-password-1"); r.Code != 200 && r.Code != 204 {
		t.Fatalf("accept: %d %s", r.Code, r.Body)
	}
	if !w.tokenRevoked(ct.ID) {
		t.Fatal("the token survived the reset by link")
	}
	// the command line (the same call)
	dana := w.newUser("dana", rbac.RoleModerator, rbac.AllScope)
	dt := w.mkToken(dana, "ci", bind(rbac.RoleModerator, rbac.AllScope))
	if err := w.au.ResetTwoFactor(w.userID("dana")); err != nil {
		t.Fatal(err)
	}
	if !w.tokenRevoked(dt.ID) {
		t.Fatal("the token survived the reset on the command line")
	}
	// and the bindings of the ended tokens are gone with them
	for _, id := range []string{t1.ID, bt.ID, ct.ID, dt.ID} {
		if len(w.rbac.BindingsOf(rbac.TokenSubject(id))) != 0 {
			t.Fatalf("token %s kept its bindings", id)
		}
	}
}

// Item 5: the one-time link of -reset-password (made by the host, no creator account) opens through the API, once.
func TestHostPasswordResetLinkWorksThroughTheAPI(t *testing.T) {
	w := newWorld(t)
	tok, _, err := w.au.HostPasswordReset(w.userID("admin"))
	if err != nil {
		t.Fatal(err)
	}
	w.expect(w.do("POST", "/api/invite/lookup", m{"token": tok}, nil, ""), 200, "")
	cookie, r := w.accept(tok, "a-brand-new-password-1")
	if r.Code != 200 && r.Code != 204 || cookie == "" {
		t.Fatalf("accept: %d %s", r.Code, r.Body)
	}
	if _, r := w.accept(tok, "a-brand-new-password-2"); r.Code != 404 {
		t.Fatalf("the link worked twice: %d", r.Code)
	}
	// the old session of the owner ended with the reset; the new one is the owner's again
	w.expect(w.do("GET", "/api/auth/me", nil, nil, w.admin), 401, "")
	w.expect(w.do("GET", "/api/auth/me", nil, nil, cookie), 200, "")
}

// Item 8, the file path: an upload that moves a provider to another issuer but keeps its stored secret file would
// send the stored secret there. It must bring a new secret (a different file content).
func TestUploadMovingTheIssuerNeedsANewSecret(t *testing.T) {
	w := newWorld(t)
	dir := filepath.Join(w.srv.d.Config.DataDir, "secrets")
	os.MkdirAll(dir, 0o700)
	os.WriteFile(filepath.Join(dir, "kc.secret"), []byte("kc-client-secret-value\n"), 0o600)
	file := func(issuer string) string {
		return "version: 1\nproviders:\n  - id: kc\n    kind: oidc\n    name: K\n    issuer: " + issuer + "\n    clientId: c\n    clientSecretFile: secrets/kc.secret\n"
	}
	mal := w.authAdmin("mallory")
	w.expect(w.putConfig(w.admin, file("https://sso.example.org")), 200, "")
	r := w.putConfig(mal, file("https://attacker.example"))
	if r.Code != 422 || !hasCode(problemsOf(t, r), "issuer_secret") {
		t.Fatalf("a new issuer with the old secret: %d %s", r.Code, r.Body)
	}
	if got, _ := w.srv.d.IDP.Get("kc"); got.Config.Issuer != "https://sso.example.org" {
		t.Fatalf("the issuer moved to %s", got.Config.Issuer)
	}
	// with a new secret it goes through; the file on disk (the host's decision) was never limited
	os.WriteFile(filepath.Join(dir, "kc.secret"), []byte("the-new-issuers-own-secret\n"), 0o600)
	w.expect(w.putConfig(mal, file("https://attacker.example")), 200, "")
}

// Round 2, point 2: removing a binding judges with the ceiling of making and managing it. An actor with group
// rights only cannot take away the direct binding of an account and then manage the bare account.
func TestGroupRightsCannotRemoveADirectBindingToManageTheAccount(t *testing.T) {
	p := newProvWorld(t)
	_, op := p.groupHolder()
	mod, _ := p.invite(p.admin, "modest", modBinding("eu"))
	bid := func() string {
		bs := jm(t, p.do("GET", "/api/users/"+mod, nil, nil, p.admin))["bindings"].([]any)
		if len(bs) != 1 {
			t.Fatalf("bindings: %v", bs)
		}
		return fmt.Sprint(int64(bs[0].(m)["id"].(float64)))
	}
	id := bid()
	p.expect(p.do("DELETE", "/api/bindings/"+id, nil, nil, op), 403, "forbidden")
	if bid() != id {
		t.Fatal("the binding changed")
	}
	p.expect(p.do("POST", "/api/users/"+mod+"/invite", nil, nil, op), 403, "forbidden")
	p.expect(p.do("DELETE", "/api/users/"+mod, nil, nil, op), 403, "forbidden")
	// a direct Super admin still removes it
	p.expect(p.do("DELETE", "/api/bindings/"+id, nil, nil, p.admin), 204, "")
}

// Round 2, point 4: nobody revokes an open invite of their own account (the host's link may be the only way back in),
// while an administrator may still revoke the invite of another account.
func TestNobodyRevokesTheirOwnOpenInvite(t *testing.T) {
	w := newWorld(t)
	boss := w.newUser("boss", rbac.RoleSuperAdmin, rbac.AllScope)
	bossID := w.userID("boss")
	u, _ := w.au.UserByID(bossID)
	tok, _, err := w.au.CreateInvite(bossID, auth.User{Username: auth.HostInviteBy})
	if err != nil {
		t.Fatal(err)
	}
	w.expect(w.do("DELETE", "/api/users/"+bossID+"/invite", nil, nil, boss), 403, "forbidden")
	if _, _, err := w.au.LookupInvite(tok, nil); err != nil {
		t.Fatalf("the invite was revoked: %v", err)
	}
	w.expect(w.do("DELETE", "/api/users/"+bossID+"/invite", nil, nil, w.admin), 204, "")
	if _, _, err := w.au.LookupInvite(tok, nil); err == nil {
		t.Fatalf("another administrator could not revoke the invite of %s", u.Username)
	}
}

// otherProcess is a second auth service on the database of the running commander: what the recovery commands of the
// command line see (its own memory, no API server and no hooks).
func (w *world) otherProcess() *auth.Service {
	w.t.Helper()
	au, _, err := auth.NewWithOptions(w.st, w.t.TempDir(), auth.Options{Cost: bcrypt.MinCost})
	if err != nil {
		w.t.Fatal(err)
	}
	return au
}

// Round 2, point 5: a recovery command on the command line ends the tokens of an account and their bindings; the
// running commander, which never heard of it, may then delete the role those tokens were bound to, without a restart.
func TestRoleOfATokenEndedByTheCommandLineCanBeDeleted(t *testing.T) {
	w := newWorld(t)
	boss := w.newUser("boss", rbac.RoleSuperAdmin, rbac.AllScope)
	role := w.mustRole("Ops", rbac.ServersView)
	reset := w.mustRole("Ops2", rbac.ServersView)
	tk := w.mkToken(w.admin, "ci", bind(role, rbac.AllScope))
	carl := w.newUser("carl", rbac.RoleSuperAdmin, rbac.AllScope)
	tk2 := w.mkToken(carl, "ci2", bind(reset, rbac.AllScope))
	w.expect(w.do("DELETE", "/api/roles/"+role, nil, nil, boss), 409, "")
	adminID, carlID := w.userID("admin"), w.userID("carl")
	cli := w.otherProcess()
	if _, _, err := cli.HostPasswordReset(adminID); err != nil {
		t.Fatal(err)
	}
	w.expect(w.do("DELETE", "/api/roles/"+role, nil, nil, boss), 204, "")
	// the two-factor reset of the command line is the same
	if err := w.otherProcess().ResetTwoFactor(carlID); err != nil {
		t.Fatal(err)
	}
	w.expect(w.do("DELETE", "/api/roles/"+reset, nil, nil, boss), 204, "")
	if !w.tokenRevoked(tk.ID) || !w.tokenRevoked(tk2.ID) {
		t.Fatal("the tokens live")
	}
}
