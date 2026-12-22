// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"encoding/base32"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/idp"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/auth"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/mfa"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
)

// Second review of PR #54 (R2-I1 and minors 3, 4, 6, 7, 8): regression tests of its proofs of concept.

func (w *world) stageOf(name string) string {
	w.t.Helper()
	r := w.do("POST", "/api/auth/login", map[string]string{"username": name, "password": "a-long-enough-pass"}, nil, "")
	if r.Code != 204 {
		w.t.Fatalf("login %s: %d %s", name, r.Code, r.Body)
	}
	me := w.do("GET", "/api/auth/me", nil, nil, setCookie(r, CookieName))
	st, _ := jsonOf(me.Body)["stage"].(string)
	return st
}

// R2-I1: a role editor must not switch a role that an account it cannot manage holds.
func TestR2I1EditorCannotSwitchALesserRoleASuperAdminAlsoHolds(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	sa2 := w.newUser("owner2", rbac.RoleSuperAdmin, rbac.AllScope)
	sa2id := w.userIDByName("owner2")
	staff := w.mustRole("Staff", rbac.ServersView)
	w.rbac.AddBinding(staff, rbac.UserSubject(sa2id), rbac.AllScope)
	ed := w.custom("editor", "RBAC + servers.view", []rbac.Perm{rbac.RBACManage, rbac.ServersView})
	for _, on := range []bool{true, false} {
		r := w.do("PATCH", "/api/roles/"+staff, map[string]any{"requireTwoFactor": on}, nil, ed)
		if r.Code != 403 {
			t.Fatalf("editor switches Staff to %v while a Super admin holds it: %d %s", on, r.Code, r.Body)
		}
	}
	sa2 = w.loginAs("owner2", "a-long-enough-pass") // the bindings above ended the first session
	for _, on := range []bool{true, false} {
		w.do("PATCH", "/api/roles/"+staff, map[string]any{"requireTwoFactor": on}, nil, ed)
	}
	if r := w.do("GET", "/api/auth/me", nil, nil, sa2); r.Code != 200 {
		t.Fatalf("the Super admin's session ended: %d", r.Code)
	}
	if st := w.stageOf("owner2"); st != "full" {
		t.Fatalf("the Super admin was sent to %q", st)
	}
	// a built-in role inside the editor's ceiling
	w.rbac.AddBinding(rbac.RoleViewer, rbac.UserSubject(sa2id), rbac.AllScope)
	var vperms []rbac.Perm
	for _, rl := range w.rbac.Roles() {
		if rl.ID == rbac.RoleViewer {
			vperms = append(vperms, rl.Perms...)
		}
	}
	ed2 := w.custom("editor2", "RBAC + viewer perms", append([]rbac.Perm{rbac.RBACManage}, vperms...))
	if r := w.do("PATCH", "/api/roles/"+rbac.RoleViewer, map[string]any{"requireTwoFactor": true}, nil, ed2); r.Code != 403 {
		t.Fatalf("editor switches built-in Viewer held by a Super admin: %d %s", r.Code, r.Body)
	}
	// an actor holding every Super admin permission without a direct Super admin binding can manage the Super admin
	// (it holds all it holds) but still may not switch a role the Super admin holds
	var allp []rbac.Perm
	for _, rl := range w.rbac.Roles() {
		if rl.ID == rbac.RoleSuperAdmin {
			allp = append(allp, rl.Perms...)
		}
	}
	ev := w.custom("everything", "Every SA permission", allp)
	if r := w.do("PATCH", "/api/roles/"+staff, map[string]any{"requireTwoFactor": true}, nil, ev); r.Code != 403 {
		t.Fatalf("a holder of every permission without a Super admin binding: %d %s", r.Code, r.Body)
	}
	// a direct all-scope Super admin may
	if r := w.do("PATCH", "/api/roles/"+staff, map[string]any{"requireTwoFactor": true}, nil, w.admin); r.Code != 200 {
		t.Fatalf("the Super admin cannot switch: %d %s", r.Code, r.Body)
	}
}

func TestR2I1TheEditorMustManageEveryDirectHolderAndTokenOwner(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	staff := w.mustRole("Staff", rbac.ServersView)
	ed := w.custom("editor", "RBAC + servers.view", []rbac.Perm{rbac.RBACManage, rbac.ServersView})
	w.newUser("ann", staff, rbac.AllScope)
	// only holders the editor may manage: allowed
	if r := w.do("PATCH", "/api/roles/"+staff, map[string]any{"requireTwoFactor": true}, nil, ed); r.Code != 200 {
		t.Fatalf("a role of manageable holders: %d %s", r.Code, r.Body)
	}
	// a holder with more than the editor holds (a moderator also holds Staff): refused
	bob := w.newUser("bob", rbac.RoleModerator, rbac.AllScope)
	_ = bob
	w.rbac.AddBinding(staff, rbac.UserSubject(w.userIDByName("bob")), rbac.AllScope)
	if r := w.do("PATCH", "/api/roles/"+staff, map[string]any{"requireTwoFactor": false}, nil, ed); r.Code != 403 {
		t.Fatalf("a holder the editor cannot manage: %d %s", r.Code, r.Body)
	}
	if !roleFlag(w, staff) {
		t.Fatal("the refused switch changed the role")
	}
	// the owner of a token bound to the role counts as a holder
	staff2 := w.mustRole("Staff2", rbac.ServersView)
	w.newUser("carl", rbac.RoleSuperAdmin, rbac.AllScope)
	tok, _, err := w.au.CreateToken("t", w.userIDByName("carl"), w.userIDByName("carl"), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	w.rbac.AddBinding(staff2, rbac.TokenSubject(tok.ID), rbac.AllScope)
	if r := w.do("PATCH", "/api/roles/"+staff2, map[string]any{"requireTwoFactor": true}, nil, ed); r.Code != 403 {
		t.Fatalf("a token owned by a Super admin: %d %s", r.Code, r.Body)
	}
}

func roleFlag(w *world, id string) bool {
	r, _ := w.rbac.Role(id)
	return r.RequireTwoFactor
}

// Minors 6 and 7: the flag is checked before anything is written; a created role has its audit row.
func TestR2RoleCreateWithTheFlagIsAtomicAndAudited(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	var all []string
	var allp []rbac.Perm
	for _, rl := range w.rbac.Roles() {
		if rl.ID == rbac.RoleSuperAdmin {
			for _, x := range rl.Perms {
				all = append(all, string(x))
				allp = append(allp, x)
			}
		}
	}
	ev := w.custom("everything", "Every SA permission", allp) // every permission, but no Super admin binding
	created := w.auditCount("role.create")
	r := w.do("POST", "/api/roles", map[string]any{"name": "AllButNoDirect", "permissions": all, "requireTwoFactor": true}, nil, ev)
	if r.Code != 403 {
		t.Fatalf("refused flag: %d %s", r.Code, r.Body)
	}
	for _, rl := range w.rbac.Roles() {
		if rl.Name == "AllButNoDirect" {
			t.Fatal("a refused flag left the role behind")
		}
	}
	if got := w.auditCount("role.create"); got != created {
		t.Errorf("role.create rows %d -> %d for a refused create", created, got)
	}
	// without the flag the same role is fine, and so is the flag for a direct Super admin
	if r := w.do("POST", "/api/roles", map[string]any{"name": "AllNoFlag", "permissions": all}, nil, ev); r.Code != 201 {
		t.Fatalf("create without the flag: %d %s", r.Code, r.Body)
	}
	created = w.auditCount("role.create")
	r = w.do("POST", "/api/roles", map[string]any{"name": "Flagged", "permissions": []string{"servers.view"}, "requireTwoFactor": true}, nil, w.admin)
	if r.Code != 201 || jsonOf(r.Body)["requireTwoFactor"] != true {
		t.Fatalf("create with the flag: %d %s", r.Code, r.Body)
	}
	if got := w.auditCount("role.create"); got != created+1 {
		t.Errorf("role.create rows %d -> %d", created, got)
	}
}

// Minor 4: at the global cap a new client is refused with 429 and nobody's ceremony is evicted.
func TestR2PasswordlessCeremonyTableRefusesNewClientsAtTheCap(t *testing.T) {
	t.Parallel()
	e := setup(t)
	e.idp.PublicURL = "http://localhost:" + e.ts.URL[strings.LastIndex(e.ts.URL, ":")+1:]
	now := e.srv.now()
	e.srv.loginCeremonies.putFor("victim", "login:victim", ceremony{}, now)
	for i := 0; i < maxCeremonies/maxCeremoniesPerClient+1; i++ {
		for j := 0; j < maxCeremoniesPerClient; j++ {
			e.srv.loginCeremonies.putFor(fmt.Sprintf("a%d", i), fmt.Sprintf("login:a%d-%d", i, j), ceremony{}, now)
		}
	}
	if _, ok := e.srv.loginCeremonies.take("login:victim", now); !ok {
		t.Fatal("a flood of clients evicted another client's ceremony")
	}
	e.srv.loginCeremonies.putFor("victim", "login:victim", ceremony{}, now)
	// the table is full of live ceremonies: a client with none is refused through the API
	r := e.do("POST", "/api/auth/passkey/begin", nil, map[string]string{"X-Forwarded-For": "203.0.113.9"}, "")
	if n := e.srv.loginCeremonies.m.Live(now); n < maxCeremonies {
		t.Fatalf("the table is not full (%d live), the test proves nothing", n)
	}
	if r.Code != 429 {
		t.Fatalf("a new client at the cap: %d %s", r.Code, r.Body)
	}
	if _, ok := e.srv.loginCeremonies.take("login:victim", now); !ok {
		t.Fatal("the refusal evicted a ceremony")
	}
	// a client at its own quota still replaces only its own oldest
	for j := 0; j < 2*maxCeremoniesPerClient; j++ {
		if !e.srv.loginCeremonies.putFor("a0", fmt.Sprintf("login:a0-again-%d", j), ceremony{}, now) {
			t.Fatal("a client with ceremonies of its own was refused")
		}
	}
}

// Minor 3: a provider reauth needs auth_time in the ID token, at or after the start of the flow.
func TestR2ProviderReauthChecksAuthTime(t *testing.T) {
	p := newProvWorld(t)
	p.oidcLogin("sub-1")
	pu, _ := p.au.FindProviderUser("keycloak", "sub-1")
	p.rbac.AddBinding(rbac.RoleModerator, rbac.UserSubject(pu.ID), rbac.AllScope)
	sess, _ := p.oidcLogin("sub-1")
	clock := p.skewClock()
	clock.add(auth.FreshTTL + time.Minute)
	try := func() string {
		cb := p.reauthVisit(sess, "keycloak", "/tokens", func(a string) string { return p.oidc.Authorize(p.t, a, "sub-1") })
		return cb.H.Get("Location")
	}
	tokenOK := func() bool {
		r := p.do("POST", "/api/tokens", map[string]any{"name": "x", "expiresInDays": 1, "bindings": []any{bind(rbac.RoleModerator, rbac.AllScope)}}, nil, sess)
		return r.Code == 201
	}
	p.oidc.OmitAuthTime = true
	if loc := try(); !strings.HasPrefix(loc, "/tokens?reauth=error") || tokenOK() {
		t.Fatalf("an ID token without auth_time refreshed the session: %s", loc)
	}
	p.oidc.OmitAuthTime = false
	p.oidc.AuthTimeAgo = time.Hour // the provider answered from its own old session
	if loc := try(); !strings.HasPrefix(loc, "/tokens?reauth=error") || tokenOK() {
		t.Fatalf("an old auth_time refreshed the session: %s", loc)
	}
	p.oidc.AuthTimeAgo = 30 * time.Second // within the clock skew
	if loc := try(); !strings.HasPrefix(loc, "/tokens?reauth=ok") || !tokenOK() {
		t.Fatalf("a fresh auth_time was refused: %s", loc)
	}
}

// Minor 8: adding a factor and removing one cannot interleave (the recovery codes of a new passkey survive).
func TestR2AddingAFactorWaitsForFactorMu(t *testing.T) {
	t.Parallel()
	e := setup(t)
	ann := e.newUser("ann", rbac.RoleViewer, rbac.AllScope)
	e.reauthPassword(ann, "a-long-enough-pass")
	r := e.do("POST", "/api/account/totp", map[string]any{}, nil, ann)
	if r.Code != 200 {
		t.Fatalf("begin: %d %s", r.Code, r.Body)
	}
	secret := secretOf(t, r.Body)
	e.srv.factorMu.Lock()
	var wg sync.WaitGroup
	var done resp
	wg.Add(1)
	go func() {
		defer wg.Done()
		done = e.do("POST", "/api/account/totp/confirm", map[string]string{"code": mfa.Code(secret, time.Now())}, nil, ann)
	}()
	time.Sleep(300 * time.Millisecond)
	if e.au.HasSecondFactor(e.userIDByName("ann")) {
		t.Fatal("a factor was added while a removal held factorMu")
	}
	e.srv.factorMu.Unlock()
	wg.Wait()
	if done.Code != 200 || !strings.Contains(string(done.Body), "recoveryCodes") {
		t.Fatalf("confirm after the lock: %d %s", done.Code, done.Body)
	}
}

func secretOf(t *testing.T, body []byte) []byte {
	t.Helper()
	b, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(jsonOf(body)["secret"].(string))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Proofs of concept of the second review that held: they stay as regression tests.

func TestR2LockDoesNotLeakAtThePasswordStep(t *testing.T) {
	t.Parallel()
	e := setup(t, proxied)
	ann := e.newUser("ann", rbac.RoleViewer, rbac.AllScope)
	e.reauthPassword(ann, "a-long-enough-pass")
	secret, _, _ := e.enrolTOTP(ann)
	e.newUser("bob", rbac.RoleViewer, rbac.AllScope)
	id := e.userIDByName("ann")
	clock := e.skewClock()
	for i := 0; i < auth.SecondFactorCap; i++ {
		clock.add(11 * time.Minute)
		r := e.do("POST", "/api/auth/login", map[string]string{"username": "ann", "password": "a-long-enough-pass"}, xff(i), "")
		h := ticketHdr(setCookie(r, TicketCookieName))
		h["X-Forwarded-For"] = xff(i)["X-Forwarded-For"]
		e.do("POST", "/api/auth/2fa", map[string]string{"method": "totp", "code": wrongTOTP(secret, e.au.Now())}, h, "")
	}
	if _, locked := e.au.SecondLock(id); !locked {
		t.Fatal("could not lock")
	}
	wrongPw := func(name string, i int) resp {
		return e.do("POST", "/api/auth/login", map[string]string{"username": name, "password": "wrong-password-xx"}, xff(200+i), "")
	}
	a, b, c := wrongPw("ann", 1), wrongPw("bob", 2), wrongPw("nobody", 3)
	if a.Code != 401 || b.Code != 401 || c.Code != 401 || string(a.Body) != string(b.Body) || string(b.Body) != string(c.Body) {
		t.Errorf("a wrong password answers differently: %d %s | %d %s | %d %s", a.Code, a.Body, b.Code, b.Body, c.Code, c.Body)
	}
	if a.H.Get("Retry-After") != "" || b.H.Get("Retry-After") != "" || c.H.Get("Retry-After") != "" {
		t.Error("a wrong password carries Retry-After")
	}
	r := e.do("POST", "/api/auth/login", map[string]string{"username": "ann", "password": "a-long-enough-pass"}, xff(300), "")
	if r.Code != 200 || setCookie(r, TicketCookieName) == "" {
		t.Errorf("the right password of the locked account: %d %s", r.Code, r.Body)
	}
}

func TestR2AuthorizationVariantsAndCSRF(t *testing.T) {
	t.Parallel()
	e := setup(t)
	cookie := e.newUser("viewer", rbac.RoleViewer, rbac.AllScope)
	for _, h := range []string{"Basic dXNlcjpwYXNz", "Negotiate abc", "Bearer", "bearer\tx", "  Bearer   x", "Bearerx", "Digest x"} {
		r := e.do("DELETE", "/api/account/sessions", nil, map[string]string{"Authorization": h, "X-Panel": ""}, cookie)
		g := e.do("GET", "/api/auth/me", nil, map[string]string{"Authorization": h}, cookie)
		t.Logf("%-22q state-changing without X-Panel: %d %s | GET me: %d", h, r.Code, errCode(r.Body), g.Code)
		if r.Code != 403 && r.Code != 401 {
			t.Errorf("%q let a cross-site state change through: %d", h, r.Code)
		}
	}
}

func TestR2ReauthReturnTargets(t *testing.T) {
	p := newProvWorld(t)
	p.oidcLogin("sub-1")
	pu, _ := p.au.FindProviderUser("keycloak", "sub-1")
	p.rbac.AddBinding(rbac.RoleViewer, rbac.UserSubject(pu.ID), rbac.AllScope)
	sess, _ := p.oidcLogin("sub-1")
	for _, ret := range []string{"//evil.example", "/\\evil.example", "/tokens/../../evil", "/tokens?x=1", "/tokens#a", "javascript:alert(1)", "/password", "/TOKENS", " /tokens"} {
		st := p.rawGet("/api/auth/start?provider=keycloak&reauth=1&return="+url.QueryEscape(ret), sess)
		fl := cookieNamed(st, idp.CookieName)
		u, _ := url.Parse(st.H.Get("Location"))
		ru, _ := url.Parse(u.Query().Get("redirect_uri"))
		cb := p.rawGet(ru.Path+"?code="+url.QueryEscape(p.oidc.Authorize(p.t, st.H.Get("Location"), "sub-1"))+"&state="+url.QueryEscape(u.Query().Get("state")), "", &http.Cookie{Name: idp.CookieName, Value: fl})
		if loc := cb.H.Get("Location"); strings.HasPrefix(loc, "//") || strings.Contains(loc, "evil") || strings.Contains(loc, ":") {
			t.Errorf("redirect %q", loc)
		}
	}
	// a stale session cookie used on the callback (the flow belongs to another browser): refused
	st := p.rawGet("/api/auth/start?provider=keycloak&reauth=1&return=/tokens", sess)
	u, _ := url.Parse(st.H.Get("Location"))
	ru, _ := url.Parse(u.Query().Get("redirect_uri"))
	cb := p.rawGet(ru.Path+"?code="+url.QueryEscape(p.oidc.Authorize(p.t, st.H.Get("Location"), "sub-1"))+"&state="+url.QueryEscape(u.Query().Get("state")), "")
	if loc := cb.H.Get("Location"); !strings.HasPrefix(loc, "/login?error=state") {
		t.Errorf("a callback without the flow cookie: %s", loc)
	}
}
