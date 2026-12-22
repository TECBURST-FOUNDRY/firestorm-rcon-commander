// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"context"
	"encoding/base32"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/auth"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/idp"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/mfa"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
)

// Regression tests of the security review of PR #54 (I1 to I3 and the minors); the decisions are in the spec,
// section "Security review of PR #54: decisions".

// skew moves the clock of the auth service forward (sessions are made at real time, then age).
type skew struct{ ns atomic.Int64 }

func (e *testEnv) skewClock() *skew {
	s := &skew{}
	e.au.Now = func() time.Time { return time.Now().Add(time.Duration(s.ns.Load())) }
	return s
}

func (s *skew) add(d time.Duration) { s.ns.Add(int64(d)) }

func xff(i int) map[string]string {
	return map[string]string{"X-Forwarded-For": fmt.Sprintf("198.51.%d.%d", i/250, i%250+1)}
}

// reauthPassword makes a session explicitly fresh (an account without a second factor).
func (e *testEnv) reauthPassword(cookie, pw string) {
	e.t.Helper()
	if r := e.do("POST", "/api/account/reauth", map[string]string{"method": "password", "value": pw}, nil, cookie); r.Code != 204 {
		e.t.Fatalf("reauth: %d %s", r.Code, r.Body)
	}
}

// ---- I1: the second-factor failure cap ----

func TestI1LockedAccountAnswersWithRetryAfterAndAuditsOnce(t *testing.T) {
	t.Parallel()
	e := setup(t, proxied)
	clock := e.skewClock()
	ann := e.newUser("ann", rbac.RoleViewer, rbac.AllScope)
	e.reauthPassword(ann, "a-long-enough-pass")
	secret, codes, _ := e.enrolTOTP(ann)
	i := 0
	ticket := func() map[string]string {
		i++
		clock.add(11 * time.Minute) // the pacing of the second step (10 minute window) is not what is tested here
		r := e.do("POST", "/api/auth/login", map[string]string{"username": "ann", "password": "a-long-enough-pass"}, xff(i), "")
		if r.Code != 200 {
			t.Fatalf("password step: %d %s", r.Code, r.Body)
		}
		h := ticketHdr(setCookie(r, TicketCookieName))
		h["X-Forwarded-For"] = xff(i)["X-Forwarded-For"]
		return h
	}
	wrong := func(h map[string]string, secret []byte) resp {
		return e.do("POST", "/api/auth/2fa", map[string]string{"method": "totp", "code": wrongTOTP(secret, e.au.Now())}, h, "")
	}
	for n := 0; n < auth.SecondFactorCap; n++ {
		if r := wrong(ticket(), secret); r.Code != 401 || errCode(r.Body) != "invalid_code" {
			t.Fatalf("guess %d: %d %s", n, r.Code, r.Body)
		}
	}
	if n := e.auditCount("user.2fa_locked"); n != 1 {
		t.Fatalf("the cap left %d audit rows user.2fa_locked, want 1", n)
	}
	r := e.do("POST", "/api/auth/2fa", map[string]string{"method": "totp", "code": mfa.Code(secret, e.au.Now().Add(mfa.Period*time.Second))}, ticket(), "")
	if r.Code != 429 || errCode(r.Body) != "second_factor_locked" || r.H.Get("Retry-After") == "" {
		t.Fatalf("the right code of a locked account: %d %s retry-after=%q", r.Code, r.Body, r.H.Get("Retry-After"))
	}
	if n := e.auditCount("user.2fa_locked"); n != 1 {
		t.Fatalf("%d audit rows after more attempts", n)
	}
	// recovery codes still work
	r = e.do("POST", "/api/auth/2fa", map[string]string{"method": "recovery", "code": codes[0]}, ticket(), "")
	if r.Code != 200 || setCookie(r, CookieName) == "" {
		t.Fatalf("recovery code of a locked account: %d %s", r.Code, r.Body)
	}
	sess := setCookie(r, CookieName)
	// the state is shown on the account's security page and, for an admin, on the user page
	sec := jsonOf(e.do("GET", "/api/account/security", nil, nil, sess).Body)
	if sec["twoFactorLockedUntil"] == nil {
		t.Errorf("the account page hides the lock: %v", sec)
	}
	uid := e.userIDByName("ann")
	admin := e.login()
	ub := jsonOf(e.do("GET", "/api/users/"+uid, nil, nil, admin).Body)
	if ub["twoFactorLockedUntil"] == nil {
		t.Errorf("the user page hides the lock: %v", ub)
	}
	// reauth by TOTP answers the same way; by recovery code it works
	r = e.do("POST", "/api/account/reauth", map[string]string{"method": "totp", "value": mfa.Code(secret, e.au.Now().Add(mfa.Period*time.Second))}, nil, sess)
	if r.Code != 429 || errCode(r.Body) != "second_factor_locked" || r.H.Get("Retry-After") == "" {
		t.Errorf("reauth by TOTP: %d %s", r.Code, r.Body)
	}
	r = e.do("POST", "/api/account/reauth", map[string]string{"method": "recovery", "value": codes[1]}, nil, sess)
	if r.Code != 204 {
		t.Errorf("reauth by recovery code: %d %s", r.Code, r.Body)
	}
	// an admin reset opens the way again
	e.expect(e.do("DELETE", "/api/users/"+uid+"/two-factor", nil, nil, admin), 204, "")
	if ub := jsonOf(e.do("GET", "/api/users/"+uid, nil, nil, admin).Body); ub["twoFactorLockedUntil"] != nil {
		t.Errorf("the lock survives an admin reset: %v", ub)
	}
}

// wrongTOTP is a code that none of the steps around now accepts.
func wrongTOTP(secret []byte, now time.Time) string {
	bad := map[string]bool{}
	for d := -2; d <= 2; d++ {
		bad[mfa.Code(secret, now.Add(time.Duration(d)*mfa.Period*time.Second))] = true
	}
	for i := 0; ; i++ {
		if c := fmt.Sprintf("%06d", i); !bad[c] {
			return c
		}
	}
}

// ---- I2: provider sessions and freshness ----

// reauthVisit is the provider login in reauth mode: the link carries the session, the callback does not (the
// browser comes back from the provider with a cookie that SameSite=Strict withholds).
func (p *provWorld) reauthVisit(session, provider, ret string, authorize func(authURL string) string) (cb resp) {
	p.t.Helper()
	st := p.rawGet("/api/auth/start?provider="+provider+"&reauth=1&return="+url.QueryEscape(ret), session)
	if st.Code != 302 || strings.HasPrefix(st.H.Get("Location"), "/login") {
		p.t.Fatalf("reauth start: %d %s", st.Code, st.H.Get("Location"))
	}
	auth := st.H.Get("Location")
	flow := cookieNamed(st, idp.CookieName)
	u, _ := url.Parse(auth)
	if u.Query().Get("prompt") != "login" && provider == "keycloak" {
		p.t.Errorf("the provider is not asked for a new login: %s", auth)
	}
	code := authorize(auth)
	ru, _ := url.Parse(u.Query().Get("redirect_uri"))
	return p.rawGet(ru.Path+"?code="+url.QueryEscape(code)+"&state="+url.QueryEscape(u.Query().Get("state")), "", &http.Cookie{Name: idp.CookieName, Value: flow})
}

func TestI2ProviderSessionNeedsFreshForTokensAndReauthsThroughTheProvider(t *testing.T) {
	p := newProvWorld(t)
	clock := p.skewClock()
	p.oidcLogin("sub-1")
	pu, ok := p.au.FindProviderUser("keycloak", "sub-1")
	if !ok {
		t.Fatal("no provider user")
	}
	p.rbac.AddBinding(rbac.RoleModerator, rbac.UserSubject(pu.ID), rbac.AllScope) // ends its sessions: log in again
	sess, _ := p.oidcLogin("sub-1")
	other := p.oidcLoginUser("sub-2")
	body := func() map[string]any {
		return map[string]any{"name": "persist", "expiresInDays": 365, "bindings": []any{bind(rbac.RoleModerator, rbac.AllScope)}}
	}
	// the provider login itself is fresh
	r := p.do("POST", "/api/tokens", body(), nil, sess)
	if r.Code != 201 {
		t.Fatalf("a token right after the provider login: %d %s", r.Code, r.Body)
	}
	// a stolen cookie five minutes later is not
	clock.add(auth.FreshTTL + time.Minute)
	r = p.do("POST", "/api/tokens", body(), nil, sess)
	if r.Code != 428 || errCode(r.Body) != "reauth_required" {
		t.Fatalf("a stale provider session minted a token: %d %s", r.Code, r.Body)
	}
	if prm := jsonOf(r.Body)["error"].(map[string]any)["params"].(map[string]any); prm["method"] != "provider" || prm["provider"] != "keycloak" {
		t.Fatalf("the answer does not say how to reauth: %s", r.Body)
	}
	p.expect(p.do("GET", "/api/auth/me", nil, nil, sess), 200, "") // the session lives on, only sensitive actions need the check
	// another identity at the provider does not refresh it, and does not switch accounts
	cb := p.reauthVisit(sess, "keycloak", "/tokens", func(a string) string { return p.oidc.Authorize(p.t, a, "sub-2") })
	if cb.Code != 302 || !strings.HasPrefix(cb.H.Get("Location"), "/tokens?reauth=error") || cookieNamed(cb, CookieName) != "" {
		t.Fatalf("another identity: %d %s cookie=%q", cb.Code, cb.H.Get("Location"), cookieNamed(cb, CookieName))
	}
	if r := p.do("POST", "/api/tokens", body(), nil, sess); r.Code != 428 {
		t.Fatalf("still stale after a wrong identity: %d", r.Code)
	}
	_ = other
	// the same identity does
	cb = p.reauthVisit(sess, "keycloak", "/tokens", func(a string) string { return p.oidc.Authorize(p.t, a, "sub-1") })
	if cb.Code != 302 || !strings.HasPrefix(cb.H.Get("Location"), "/tokens?reauth=ok") || cookieNamed(cb, CookieName) != "" {
		t.Fatalf("same identity: %d %s cookie=%q", cb.Code, cb.H.Get("Location"), cookieNamed(cb, CookieName))
	}
	if r := p.do("POST", "/api/tokens", body(), nil, sess); r.Code != 201 {
		t.Fatalf("after the provider reauth: %d %s", r.Code, r.Body)
	}
	// reauth mode without a session, or with a session of another provider account, is refused
	st := p.rawGet("/api/auth/start?provider=keycloak&reauth=1", "")
	if !strings.HasPrefix(st.H.Get("Location"), "/login?error=") {
		t.Errorf("reauth start without a session: %s", st.H.Get("Location"))
	}
	// the open redirect: only known local pages are return targets
	st = p.rawGet("/api/auth/start?provider=keycloak&reauth=1&return="+url.QueryEscape("https://evil.example/"), sess)
	fl := cookieNamed(st, idp.CookieName)
	u, _ := url.Parse(st.H.Get("Location"))
	ru, _ := url.Parse(u.Query().Get("redirect_uri"))
	cb = p.rawGet(ru.Path+"?code="+url.QueryEscape(p.oidc.Authorize(p.t, st.H.Get("Location"), "sub-1"))+"&state="+url.QueryEscape(u.Query().Get("state")), "", &http.Cookie{Name: idp.CookieName, Value: fl})
	if loc := cb.H.Get("Location"); !strings.HasPrefix(loc, "/") || strings.HasPrefix(loc, "//") || strings.Contains(loc, "evil") {
		t.Errorf("redirect target %q", loc)
	}
}

// oidcLoginUser makes the account of an identity (a login) and returns its session.
func (p *provWorld) oidcLoginUser(sub string) string {
	s, _ := p.oidcLogin(sub)
	return s
}

func TestI2TokenOutlivingItsSessionNeedsAFreshProviderSession(t *testing.T) {
	// the review's PoC: a stolen provider cookie mints a 365-day token that survives "sign out everywhere"
	p := newProvWorld(t)
	clock := p.skewClock()
	p.oidcLogin("sub-1")
	pu, _ := p.au.FindProviderUser("keycloak", "sub-1")
	p.rbac.AddBinding(rbac.RoleModerator, rbac.UserSubject(pu.ID), rbac.AllScope)
	sess, _ := p.oidcLogin("sub-1")
	clock.add(time.Hour) // the cookie was stolen some time after the login
	r := p.do("POST", "/api/tokens", map[string]any{"name": "persist", "expiresInDays": 365, "bindings": []any{bind(rbac.RoleModerator, rbac.AllScope)}}, nil, sess)
	if r.Code != 428 {
		t.Fatalf("a stolen provider cookie minted a token: %d %s", r.Code, r.Body)
	}
}

// ---- I3: the two-factor switch of a role ----

func TestI3RoleEditorCannotSwitchTwoFactorOfSuperAdmin(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	sa2 := w.newUser("owner2", rbac.RoleSuperAdmin, rbac.AllScope)
	ed := w.custom("editor", "RBAC only", []rbac.Perm{rbac.RBACManage})
	for _, on := range []bool{true, false} {
		if r := w.do("PATCH", "/api/roles/super_admin", map[string]any{"requireTwoFactor": on}, nil, ed); r.Code != 403 {
			t.Fatalf("an rbac.manage editor switched it to %v: %d %s", on, r.Code, r.Body)
		}
	}
	if r := w.do("GET", "/api/auth/me", nil, nil, sa2); r.Code != 200 {
		t.Fatalf("the Super admin's session ended by a refused change: %d", r.Code)
	}
	// a Super admin with a direct all-scope binding may
	w.expect(w.do("PATCH", "/api/roles/super_admin", map[string]any{"requireTwoFactor": true}, nil, w.admin), 200, "")
	for _, on := range []bool{false, true} {
		if r := w.do("PATCH", "/api/roles/super_admin", map[string]any{"requireTwoFactor": on}, nil, ed); r.Code != 403 {
			t.Fatalf("editor %v: %d", on, r.Code)
		}
	}
	admin := w.loginAs("admin", w.pw)
	w.expect(w.do("PATCH", "/api/roles/super_admin", map[string]any{"requireTwoFactor": false}, nil, admin), 200, "")
}

func TestI3CustomRoleWithEverySuperAdminPermissionIsGuardedLikeSuperAdmin(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	var perms []string
	for _, p := range w.rbac.Roles() {
		if p.ID == rbac.RoleSuperAdmin {
			for _, x := range p.Perms {
				perms = append(perms, string(x))
			}
		}
	}
	r := w.expect(w.do("POST", "/api/roles", map[string]any{"name": "Everything", "permissions": perms}, nil, w.admin), 201, "")
	id := jsonOf(r.Body)["id"].(string)
	ed := w.custom("editor", "RBAC only", []rbac.Perm{rbac.RBACManage})
	for _, on := range []bool{true, false} {
		if r := w.do("PATCH", "/api/roles/"+id, map[string]any{"requireTwoFactor": on}, nil, ed); r.Code != 403 {
			t.Fatalf("editor %v on a role with every Super admin permission: %d %s", on, r.Code, r.Body)
		}
	}
	w.expect(w.do("PATCH", "/api/roles/"+id, map[string]any{"requireTwoFactor": true}, nil, w.admin), 200, "")
	// an ordinary role stays in the hands of an editor who may grant it
	staff := w.mustRole("Staff", rbac.ServersView)
	w.expect(w.do("PATCH", "/api/roles/"+staff, map[string]any{"requireTwoFactor": true}, nil, ed), 200, "")
}

// ---- minors 1 to 3: fresh checks ----

func TestM1SigningOutOtherSessionsNeedsAFreshCheck(t *testing.T) {
	t.Parallel()
	e := setup(t)
	clock := e.skewClock()
	owner := e.newUser("viewer", rbac.RoleViewer, rbac.AllScope)
	stolen := e.loginAs("viewer", "a-long-enough-pass")
	clock.add(auth.FreshTTL + time.Minute)
	if r := e.do("DELETE", "/api/account/sessions", nil, nil, stolen); r.Code != 428 {
		t.Fatalf("a stale session signed the others out: %d", r.Code)
	}
	var list []map[string]any
	json.Unmarshal(e.do("GET", "/api/account/sessions", nil, nil, stolen).Body, &list)
	for _, s := range list {
		if s["current"] == false {
			if r := e.do("DELETE", "/api/account/sessions/"+s["id"].(string), nil, nil, stolen); r.Code != 428 {
				t.Fatalf("a stale session ended another one: %d", r.Code)
			}
		}
	}
	if r := e.do("GET", "/api/auth/me", nil, nil, owner); r.Code != 200 {
		t.Fatalf("the owner was signed out: %d", r.Code)
	}
	// leaving oneself is no problem
	for _, s := range list {
		if s["current"] == true {
			if r := e.do("DELETE", "/api/account/sessions/"+s["id"].(string), nil, nil, stolen); r.Code != 204 {
				t.Fatalf("signing out the current session: %d", r.Code)
			}
		}
	}
	e.reauthPassword(owner, "a-long-enough-pass")
	if r := e.do("DELETE", "/api/account/sessions", nil, nil, owner); r.Code != 204 {
		t.Fatalf("after a reauth: %d", r.Code)
	}
}

func TestM2PasswordChangeNeedsAFreshCheckWhenASecondFactorIsEnrolled(t *testing.T) {
	t.Parallel()
	e := setup(t)
	clock := e.skewClock()
	ann := e.newUser("ann", rbac.RoleViewer, rbac.AllScope)
	e.reauthPassword(ann, "a-long-enough-pass")
	secret, _, nc := e.enrolTOTP(ann)
	if nc != "" {
		ann = nc
	}
	clock.add(auth.FreshTTL + time.Minute)
	change := map[string]string{"current": "a-long-enough-pass", "next": "another-long-password"}
	if r := e.do("POST", "/api/auth/password", change, nil, ann); r.Code != 428 || jsonOf(r.Body)["error"].(map[string]any)["params"].(map[string]any)["method"] != "second" {
		t.Fatalf("a stale session with a second factor changed the password: %d %s", r.Code, r.Body)
	}
	e.expect(e.do("POST", "/api/account/reauth", map[string]string{"method": "totp", "value": mfa.Code(secret, e.au.Now().Add(mfa.Period*time.Second))}, nil, ann), 204, "")
	if r := e.do("POST", "/api/auth/password", change, nil, ann); r.Code != 204 {
		t.Fatalf("after the second factor: %d %s", r.Code, r.Body)
	}
	// an account with no factor: the current password is the check, no extra prompt
	bob := e.newUser("bob", rbac.RoleViewer, rbac.AllScope)
	clock.add(auth.FreshTTL + time.Minute)
	if r := e.do("POST", "/api/auth/password", change, nil, bob); r.Code != 204 {
		t.Fatalf("no factor, stale session: %d %s", r.Code, r.Body)
	}
}

func TestM3LoginFreshnessDoesNotChangeFactors(t *testing.T) {
	t.Parallel()
	e := setup(t)
	ann := e.newUser("ann", rbac.RoleViewer, rbac.AllScope)
	// right after the login: adding a factor needs an explicit reauth
	if r := e.do("POST", "/api/account/totp", map[string]any{}, nil, ann); r.Code != 428 {
		t.Fatalf("TOTP enrolment right after the login: %d %s", r.Code, r.Body)
	}
	if r := e.do("POST", "/api/account/passkeys/begin", map[string]any{"name": "k"}, nil, ann); r.Code != 428 {
		t.Fatalf("passkey enrolment right after the login: %d %s", r.Code, r.Body)
	}
	e.reauthPassword(ann, "a-long-enough-pass")
	secret, _, nc := e.enrolTOTP(ann)
	if nc != "" {
		ann = nc
	}
	// the new session of the first factor counts as proven; a fresh login does not
	again := e.loginRaw("ann", "a-long-enough-pass", nil)
	tk := setCookie(again, TicketCookieName)
	r := e.do("POST", "/api/auth/2fa", map[string]string{"method": "totp", "code": mfa.Code(secret, time.Now().Add(mfa.Period*time.Second))}, ticketHdr(tk), "")
	sess := setCookie(r, CookieName)
	if sess == "" {
		t.Fatalf("second step: %d %s", r.Code, r.Body)
	}
	if r := e.do("DELETE", "/api/account/totp", nil, nil, sess); r.Code != 428 {
		t.Fatalf("removing the factor right after a login: %d %s", r.Code, r.Body)
	}
	if r := e.do("PUT", "/api/account/passkey-login", map[string]any{"enabled": true}, nil, sess); r.Code != 428 {
		t.Fatalf("the passwordless switch right after a login: %d %s", r.Code, r.Body)
	}
	if r := e.do("POST", "/api/account/recovery-codes", map[string]any{}, nil, sess); r.Code != 428 {
		t.Fatalf("regenerating recovery codes right after a login: %d %s", r.Code, r.Body)
	}
	// but what the login proved still opens token creation (sudo after login)
	if r := e.do("POST", "/api/tokens", map[string]any{"name": "t", "bindings": []any{bind(rbac.RoleViewer, rbac.AllScope)}}, nil, sess); r.Code != 201 {
		t.Fatalf("token right after a login with a second factor: %d %s", r.Code, r.Body)
	}
}

func TestM3EnrolmentSessionMayEnrolItsFirstFactor(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	role := w.mustRole("Staff", rbac.ServersView)
	w.expect(w.do("PATCH", "/api/roles/"+role, map[string]any{"requireTwoFactor": true}, nil, w.admin), 200, "")
	if _, err := w.au.CreateUser("bob", "", "a-long-enough-pass"); err != nil {
		t.Fatal(err)
	}
	w.rbac.AddBinding(role, rbac.UserSubject(w.userID("bob")), rbac.AllScope)
	enrol := w.loginAs("bob", "a-long-enough-pass")
	if me := jsonOf(w.do("GET", "/api/auth/me", nil, nil, enrol).Body); me["stage"] != "enrol" {
		t.Fatalf("%v", me)
	}
	if r := w.do("POST", "/api/account/totp", map[string]any{}, nil, enrol); r.Code != 200 {
		t.Fatalf("an enrolment session needs no reauth for its first factor: %d %s", r.Code, r.Body)
	}
}

// ---- minor 5: ceremony tables ----

func TestM5PasswordlessCeremoniesDoNotEvictAuthenticatedOnes(t *testing.T) {
	t.Parallel()
	e := setup(t)
	now := time.Now()
	e.srv.ceremonies.put("reg:tok", ceremony{userID: "u"}, now)
	for i := 0; i < 3*maxCeremonies; i++ {
		e.srv.loginCeremonies.putFor(fmt.Sprintf("c%d", i), fmt.Sprintf("login:%d", i), ceremony{}, now)
	}
	if _, ok := e.srv.ceremonies.take("reg:tok", now); !ok {
		t.Fatal("a flood of passwordless ceremonies evicted a passkey registration")
	}
}

func TestM5AtTheClientCapNoQuotaIsForgotten(t *testing.T) {
	t.Parallel()
	c := newCeremonies()
	now := time.Now()
	for i := 0; i < 5000; i++ { // stale entries: the table keeps the newest 4096
		c.putFor(fmt.Sprintf("y%d", i), fmt.Sprintf("login:y%d", i), ceremony{}, now)
	}
	for i := 0; i < maxCeremoniesPerClient; i++ {
		c.putFor("A", fmt.Sprintf("login:A-%d", i), ceremony{}, now)
	}
	for i := 0; i < 3500; i++ { // the client map passes its limit while A's ceremonies are live
		c.putFor(fmt.Sprintf("x%d", i), fmt.Sprintf("login:x%d", i), ceremony{}, now)
	}
	for i := maxCeremoniesPerClient; i < 2*maxCeremoniesPerClient; i++ {
		c.putFor("A", fmt.Sprintf("login:A-%d", i), ceremony{}, now)
	}
	live := 0
	for i := 0; i < 2*maxCeremoniesPerClient; i++ {
		if _, ok := c.m.Get(fmt.Sprintf("login:A-%d", i), now); ok {
			live++
		}
	}
	if live > maxCeremoniesPerClient {
		t.Fatalf("a client holds %d ceremonies after the table's client map was cleaned, its quota is %d", live, maxCeremoniesPerClient)
	}
}

// ---- minor 6: the last factor ----

func TestM6ParallelRemovalsCannotRemoveTheLastFactor(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	role := w.mustRole("Staff", rbac.ServersView)
	w.expect(w.do("PATCH", "/api/roles/"+role, map[string]any{"requireTwoFactor": true}, nil, w.admin), 200, "")
	for i := 0; i < 25; i++ {
		name := fmt.Sprintf("user%d", i)
		if _, err := w.au.CreateUser(name, "", "a-long-enough-pass"); err != nil {
			t.Fatal(err)
		}
		uid := w.userID(name)
		w.rbac.AddBinding(role, rbac.UserSubject(uid), rbac.AllScope)
		// an enrolment session may enrol; then a full session with an explicit reauth holds both factors
		b32, _, err := w.au.BeginTOTP(uid, name, "x")
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(b32)
		if err := w.au.ConfirmTOTP(uid, mfa.Code(raw, w.au.Now())); err != nil {
			t.Fatal(err)
		}
		kid, err := w.au.AddPasskey(uid, "k", fmt.Sprintf("cred-%d", i), "{}")
		if err != nil {
			t.Fatal(err)
		}
		lr, err := w.au.LoginWith(context.Background(), "9.9.9.9", name, "a-long-enough-pass", "")
		if err != nil || lr.Pending == "" {
			t.Fatal(err, lr)
		}
		st, _, _ := w.au.BeginStep2(lr.Pending, "9.9.9.9")
		res, err := st.Done("password+recovery")
		if err != nil {
			t.Fatal(err)
		}
		if err := w.au.Reauth(context.Background(), res.Token, "9.9.9.9", "totp", mfa.Code(raw, w.au.Now().Add(mfa.Period*time.Second))); err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		codes := make([]int, 2)
		for k, path := range []string{"/api/account/totp", fmt.Sprintf("/api/account/passkeys/%d", kid)} {
			wg.Add(1)
			go func(k int, path string) {
				defer wg.Done()
				codes[k] = w.do("DELETE", path, nil, nil, res.Token).Code
			}(k, path)
		}
		wg.Wait()
		if !w.au.HasSecondFactor(uid) {
			t.Fatalf("round %d: parallel removals left a required account without a factor (%v)", i, codes)
		}
	}
}

// ---- minor 8 is in cmd/rcon-commander/reset_test.go ----

// ---- minor 9: Authorization of another scheme ----

func TestM9OnlyBearerSelectsTheTokenPath(t *testing.T) {
	t.Parallel()
	e := setup(t)
	cookie := e.newUser("viewer", rbac.RoleViewer, rbac.AllScope)
	basic := map[string]string{"Authorization": "Basic dXNlcjpwYXNz"}
	if r := e.do("GET", "/api/auth/me", nil, basic, cookie); r.Code != 200 {
		t.Fatalf("a Basic header from a reverse proxy broke the cookie login: %d %s", r.Code, r.Body)
	}
	// the CSRF rule still applies: a state-changing request with a Basic header needs X-Panel like any cookie request
	r := e.do("DELETE", "/api/account/sessions", nil, map[string]string{"Authorization": "Basic dXNlcjpwYXNz", "X-Panel": ""}, cookie)
	if r.Code != 403 {
		t.Fatalf("a Basic header switched the CSRF check off: %d %s", r.Code, r.Body)
	}
	// a Bearer header still decides alone
	if r := e.do("GET", "/api/auth/me", nil, map[string]string{"Authorization": "Bearer nonsense"}, cookie); r.Code != 401 {
		t.Fatalf("a bad token fell back to the cookie: %d", r.Code)
	}
}

// ---- the sweep: every route that asks for a fresh check, for every kind of account ----

func TestEverySensitiveRouteAsksAStaleSessionOfEveryKindOfAccount(t *testing.T) {
	p := newProvWorld(t)
	clock := p.skewClock()
	tokenBody := map[string]any{"name": "t", "bindings": []any{bind(rbac.RoleViewer, rbac.AllScope)}}
	// a provider account with access
	p.oidcLogin("sub-1")
	pu, _ := p.au.FindProviderUser("keycloak", "sub-1")
	p.rbac.AddBinding(rbac.RoleViewer, rbac.UserSubject(pu.ID), rbac.AllScope)
	prov, _ := p.oidcLogin("sub-1")
	// a local account without a factor, and one with TOTP (a session from its second step)
	plain := p.newUser("plain", rbac.RoleViewer, rbac.AllScope)
	if _, err := p.au.CreateUser("withfactor", "", "a-long-enough-pass"); err != nil {
		t.Fatal(err)
	}
	wf := p.userID("withfactor")
	p.rbac.AddBinding(rbac.RoleViewer, rbac.UserSubject(wf), rbac.AllScope)
	b32, _, _ := p.au.BeginTOTP(wf, "withfactor", "x")
	raw, _ := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(b32)
	if err := p.au.ConfirmTOTP(wf, mfa.Code(raw, p.au.Now())); err != nil {
		t.Fatal(err)
	}
	lr, err := p.au.LoginWith(context.Background(), "9.9.9.9", "withfactor", "a-long-enough-pass", "")
	if err != nil || lr.Pending == "" {
		t.Fatal(err, lr)
	}
	st, _, _ := p.au.BeginStep2(lr.Pending, "9.9.9.9")
	res, err := st.Done("password+totp")
	if err != nil {
		t.Fatal(err)
	}
	factor := res.Token
	p.au.AddPasskey(wf, "k", "cred-sweep", "{}")
	clock.add(auth.FreshTTL + time.Minute)

	type route struct {
		method, path string
		body         any
	}
	// the routes of the session kind that ask for a check, with the answer per account kind: the method of the 428 (or
	// the 409 that self() gives a provider account before it asks)
	routes := []struct {
		route
		plain, factor, provider string
	}{
		{route{"POST", "/api/tokens", tokenBody}, "password", "second", "provider"},
		{route{"DELETE", "/api/account/sessions", nil}, "password", "second", "provider"},
		{route{"POST", "/api/account/totp", map[string]any{}}, "password", "second", "409"},
		{route{"DELETE", "/api/account/totp", nil}, "password", "second", "409"},
		{route{"POST", "/api/account/passkeys/begin", map[string]string{"name": "k"}}, "password", "second", "409"},
		{route{"DELETE", "/api/account/passkeys/1", nil}, "password", "second", "409"},
		{route{"PUT", "/api/account/passkey-login", map[string]any{"enabled": true}}, "password", "second", "409"},
		{route{"POST", "/api/auth/password", map[string]string{"current": "a-long-enough-pass", "next": "another-long-password"}}, "", "second", ""},
	}
	for _, rt := range routes {
		for kind, c := range map[string]struct{ cookie, want string }{"plain": {plain, rt.plain}, "factor": {factor, rt.factor}, "provider": {prov, rt.provider}} {
			if c.want == "" {
				continue // not asked of this kind (a password change of an account without a factor needs the current password only)
			}
			r := p.do(rt.method, rt.path, rt.body, nil, c.cookie)
			if c.want == "409" {
				if r.Code != 409 || errCode(r.Body) != "provider_user" {
					t.Errorf("%s %s as %s: %d %s", rt.method, rt.path, kind, r.Code, r.Body)
				}
				continue
			}
			prm, _ := jsonOf(r.Body)["error"].(map[string]any)
			params, _ := prm["params"].(map[string]any)
			if r.Code != 428 || params["method"] != c.want {
				t.Errorf("%s %s as %s: %d %s, want 428 method %s", rt.method, rt.path, kind, r.Code, r.Body, c.want)
			}
		}
	}
}

func TestProviderReauthWithDiscordAndRefusedForLocalAccounts(t *testing.T) {
	p := newProvWorld(t)
	clock := p.skewClock()
	p.disc.Members["222222222222"] = true
	p.discordLogin("222222222222")
	du, ok := p.au.FindProviderUser("discord", "222222222222")
	if !ok {
		t.Fatal("no discord user")
	}
	p.rbac.AddBinding(rbac.RoleModerator, rbac.UserSubject(du.ID), rbac.AllScope)
	sess, _ := p.discordLogin("222222222222")
	clock.add(auth.FreshTTL + time.Minute)
	body := map[string]any{"name": "t", "bindings": []any{bind(rbac.RoleViewer, rbac.AllScope)}}
	if r := p.do("POST", "/api/tokens", body, nil, sess); r.Code != 428 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	cb := p.reauthVisit(sess, "discord", "/tokens", func(a string) string {
		if !strings.Contains(a, "prompt=consent") {
			t.Errorf("Discord is not asked again: %s", a)
		}
		return p.disc.Authorize(p.t, a, "222222222222")
	})
	if !strings.HasPrefix(cb.H.Get("Location"), "/tokens?reauth=ok") {
		t.Fatalf("%d %s", cb.Code, cb.H.Get("Location"))
	}
	if r := p.do("POST", "/api/tokens", body, nil, sess); r.Code != 201 {
		t.Fatalf("after the Discord reauth: %d %s", r.Code, r.Body)
	}
	// a local account may not use the provider reauth, and a session of one provider not another's
	local := p.newUser("localone", rbac.RoleViewer, rbac.AllScope)
	st := p.rawGet("/api/auth/start?provider=keycloak&reauth=1", local)
	if !strings.HasPrefix(st.H.Get("Location"), "/login?error=") || cookieNamed(st, idp.CookieName) != "" {
		t.Errorf("a local account started a provider reauth: %d %s", st.Code, st.H.Get("Location"))
	}
	st = p.rawGet("/api/auth/start?provider=keycloak&reauth=1", sess) // a Discord session at the OIDC provider
	if !strings.HasPrefix(st.H.Get("Location"), "/login?error=") {
		t.Errorf("another provider's session: %s", st.H.Get("Location"))
	}
}
