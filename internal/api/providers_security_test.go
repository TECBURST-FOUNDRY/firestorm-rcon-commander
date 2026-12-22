// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

// Regression tests of the security review of PR #51 (C1, I1 to I4 and the minor findings). Each of the first
// ones began as a proof of concept that passed on the reviewed code ("VULNERABLE"); here the same steps must end
// without the escalation.

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/audit"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/idp"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/idp/idptest"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
)

// recorder logs the form bodies of every POST the panel sends to a provider and can stop a request.
type recorder struct {
	mu    sync.Mutex
	posts map[string][]url.Values // host+path -> forms
	hook  func(r *http.Request)
}

func (rc *recorder) RoundTrip(r *http.Request) (*http.Response, error) {
	if rc.hook != nil {
		rc.hook(r)
	}
	if r.Method == "POST" && r.Body != nil {
		b, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(b))
		f, _ := url.ParseQuery(string(b))
		rc.mu.Lock()
		if rc.posts == nil {
			rc.posts = map[string][]url.Values{}
		}
		rc.posts[r.URL.Host+r.URL.Path] = append(rc.posts[r.URL.Host+r.URL.Path], f)
		rc.mu.Unlock()
	}
	return http.DefaultTransport.RoundTrip(r)
}

func (rc *recorder) postsTo(hostPath string) []url.Values {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	return append([]url.Values(nil), rc.posts[hostPath]...)
}

func (p *provWorld) idOf(session string) string {
	return p.userID(p.meOf(session)["user"].(string))
}

// ---- C1: one callback per provider ----

// The IdP mix-up: a provider run by an attacker redirects the victim to another provider with the attacker's request
// and the victim's state. The panel must not redeem the other provider's code at the attacker's token endpoint.
func TestMixUpThroughAnotherProviderGivesNothing(t *testing.T) {
	p := newProvWorld(t)
	evil := idptest.NewOIDC(t)
	p.expect(p.do("POST", "/api/providers", m{"id": "evil", "kind": "oidc", "name": "Community SSO", "issuer": evil.URL, "clientId": evil.ClientID, "clientSecret": evil.Secret}, nil, p.admin), 201, "")
	p.expect(p.do("PATCH", "/api/providers/evil", m{"enabled": true}, nil, p.admin), 200, "")
	rec := &recorder{}
	p.idp.HTTP = &http.Client{Transport: rec, Timeout: 10 * time.Second}

	vs, _ := p.oidcLogin("victim")
	victimName := p.meOf(vs)["user"]
	p.expect(p.do("POST", "/api/users/"+p.idOf(vs)+"/bindings", m{"roleId": rbac.RoleAdmin, "scope": m{"kind": "all"}}, nil, p.admin), 201, "")

	att := p.rawGet("/api/auth/start?provider=keycloak", "")
	attFlow := cookieNamed(att, idp.CookieName)
	attAuth, _ := url.Parse(att.H.Get("Location"))
	attState := attAuth.Query().Get("state")

	vic := p.rawGet("/api/auth/start?provider=evil", "")
	vicFlow := cookieNamed(vic, idp.CookieName)
	vicAuth, _ := url.Parse(vic.H.Get("Location"))
	vicState := vicAuth.Query().Get("state")

	// evil's authorization endpoint sends the victim to Keycloak with the attacker's request and the victim's state
	q := attAuth.Query()
	q.Set("state", vicState)
	forged := *attAuth
	forged.RawQuery = q.Encode()
	code := p.oidc.Authorize(t, forged.String(), "victim")

	// Keycloak sends the victim's browser to the redirect_uri of that request, with the victim's flow cookie (provider evil)
	ru, _ := url.Parse(q.Get("redirect_uri"))
	cb := p.rawGet(ru.Path+"?code="+url.QueryEscape(code)+"&state="+url.QueryEscape(vicState), "", &http.Cookie{Name: idp.CookieName, Value: vicFlow})
	if got := cb.H.Get("Location"); got != "/login?error=state" {
		t.Fatalf("the victim's callback at another provider's path: %q", got)
	}
	evilHost := strings.TrimPrefix(evil.URL, "http://")
	if n := len(rec.postsTo(evilHost + "/token")); n != 0 {
		t.Fatalf("the attacker's token endpoint was called %d times: %v", n, rec.postsTo(evilHost+"/token"))
	}
	// the attacker never saw a code: nothing to inject into the own flow
	cb2 := p.rawGet(ru.Path+"?code=guess&state="+url.QueryEscape(attState), "", &http.Cookie{Name: idp.CookieName, Value: attFlow})
	if cookieNamed(cb2, CookieName) != "" {
		t.Fatalf("session without a code: %s", cb2.H.Get("Location"))
	}
	_ = victimName
}

// A callback whose path names another provider than the flow is refused and burns the flow.
func TestCallbackPathMustNameTheProviderOfTheFlow(t *testing.T) {
	p := newProvWorld(t)
	start := func() (flow *http.Cookie, code, state string) {
		st := p.rawGet("/api/auth/start?provider=keycloak", "")
		u, _ := url.Parse(st.H.Get("Location"))
		return &http.Cookie{Name: idp.CookieName, Value: cookieNamed(st, idp.CookieName)}, p.oidc.Authorize(t, st.H.Get("Location"), "someone"), url.QueryEscape(u.Query().Get("state"))
	}
	for _, path := range []string{"/api/auth/callback/discord", "/api/auth/callback/nope", "/api/auth/callback/KEYCLOAK"} {
		flow, code, state := start()
		if r := p.rawGet(path+"?code="+code+"&state="+state, "", flow); r.H.Get("Location") != "/login?error=state" || cookieNamed(r, CookieName) != "" {
			t.Fatalf("%s: %d %s", path, r.Code, r.H.Get("Location"))
		}
		// the refused callback consumed the flow: the right path no longer works either
		if r := p.rawGet("/api/auth/callback/keycloak?code="+code+"&state="+state, "", flow); r.H.Get("Location") != "/login?error=state" || cookieNamed(r, CookieName) != "" {
			t.Fatalf("the flow survived a refused callback: %s", r.H.Get("Location"))
		}
	}
	flow, code, state := start()
	// the old shared callback is gone
	if r := p.rawGet("/api/auth/callback?code="+code+"&state="+state, "", flow); r.Code != 401 {
		t.Fatalf("the shared callback still answers: %d", r.Code)
	}
	if r := p.rawGet("/api/auth/callback/keycloak?code="+code+"&state="+state, "", flow); cookieNamed(r, CookieName) == "" {
		t.Fatalf("the right path was refused: %s", r.H.Get("Location"))
	}
}

// Each provider has its own redirect URI, used in the authorization request and shown to the admin.
func TestEveryProviderHasItsOwnRedirectURI(t *testing.T) {
	p := newProvWorld(t)
	for _, id := range []string{"keycloak", "discord"} {
		st := p.rawGet("/api/auth/start?provider="+id, "")
		u, _ := url.Parse(st.H.Get("Location"))
		want := p.idp.PublicURL + "/api/auth/callback/" + id
		if got := u.Query().Get("redirect_uri"); got != want {
			t.Errorf("%s: redirect_uri %q, want %q", id, got, want)
		}
	}
	list := jm(t, p.expect(p.do("GET", "/api/providers", nil, nil, p.admin), 200, ""))
	if list["callbackBase"] != p.idp.PublicURL+"/api/auth/callback/" {
		t.Errorf("callbackBase: %v", list["callbackBase"])
	}
	for _, x := range list["providers"].([]any) {
		pr := x.(m)
		if pr["redirectUri"] != p.idp.PublicURL+"/api/auth/callback/"+pr["id"].(string) {
			t.Errorf("provider body: %v", pr)
		}
	}
}

// RFC 9207: when the discovery document says the provider sends iss, the callback must carry the configured issuer.
func TestAuthorizationResponseIssuerIsChecked(t *testing.T) {
	p := newProvWorld(t)
	p.oidc.ISSSupported = true
	try := func(iss string) (session, loc string) {
		st := p.rawGet("/api/auth/start?provider=keycloak", "")
		u, _ := url.Parse(st.H.Get("Location"))
		code := p.oidc.Authorize(t, st.H.Get("Location"), "a")
		cb := "/api/auth/callback/keycloak?code=" + code + "&state=" + url.QueryEscape(u.Query().Get("state"))
		if iss != "-" {
			cb += "&iss=" + url.QueryEscape(iss)
		}
		r := p.rawGet(cb, "", &http.Cookie{Name: idp.CookieName, Value: cookieNamed(st, idp.CookieName)})
		return cookieNamed(r, CookieName), r.H.Get("Location")
	}
	for _, iss := range []string{"-", "", "https://evil.example", p.oidc.URL + "/"} {
		if s, loc := try(iss); s != "" || loc != "/login?error=token" {
			t.Errorf("iss %q accepted or wrong error: %q %q", iss, s, loc)
		}
	}
	if s, loc := try(p.oidc.URL); s == "" {
		t.Errorf("the right iss was refused: %s", loc)
	}
	// a provider that does not advertise it is not asked for it
	p.oidc.ISSSupported = false
	p.idp.Update("keycloak", idp.Input{}) // forgets the cached discovery
	if s, loc := try("-"); s == "" {
		t.Errorf("no iss from a provider that does not send it: %s", loc)
	}
}

// ---- I1, I2: one gate for the identity settings of a provider ----

func TestGroupClaimChangeNeedsTheGrantCeiling(t *testing.T) {
	p := newProvWorld(t)
	strong, err := p.rbac.CreateRole(nil, "Account admin", []rbac.Perm{rbac.UsersManage, rbac.RBACManage})
	if err != nil {
		t.Fatal(err)
	}
	p.expect(p.groupBinding("group:keycloak:panel-admins", strong.ID, m{"kind": "all"}), 201, "")
	am := p.custom("authman", "Auth manager", []rbac.Perm{rbac.AuthManage})
	p.expect(p.do("PATCH", "/api/providers/keycloak", m{"groupClaim": "email"}, nil, am), 403, "forbidden")
	// the mallory of the review: her profile field says panel-admins
	p.oidc.Email = "panel-admins"
	s, _ := p.oidcLogin("mallory")
	if body := string(p.do("GET", "/api/auth/me", nil, nil, s).Body); strings.Contains(body, "rbac.manage") {
		t.Fatalf("escalation: %s", body)
	}
	// the Super admin may; so may someone who holds everything the bindings grant
	p.expect(p.do("PATCH", "/api/providers/keycloak", m{"groupClaim": "groups"}, nil, p.admin), 200, "")
	both := p.custom("both", "Auth and accounts", []rbac.Perm{rbac.AuthManage, rbac.UsersManage, rbac.RBACManage})
	p.expect(p.do("PATCH", "/api/providers/keycloak", m{"groupClaim": "roles"}, nil, both), 200, "")
	// renaming changes no identity setting: the form sends every field, equal values are no change
	p.expect(p.do("PATCH", "/api/providers/keycloak", m{"name": "Keycloak 2", "issuer": p.oidc.URL, "clientId": p.oidc.ClientID, "scopes": []string{"openid", "profile", "email"}, "groupClaim": "roles", "allowedEmailDomains": []string{}}, nil, am), 200, "")
}

func TestIssuerSwapBeforeTheFirstLoginIsRefused(t *testing.T) {
	p := newProvWorld(t)
	p.expect(p.do("POST", "/api/providers", m{"id": "corp", "kind": "oidc", "name": "Corp", "issuer": p.oidc.URL, "clientId": p.oidc.ClientID, "clientSecret": p.oidc.Secret}, nil, p.admin), 201, "")
	p.expect(p.do("PATCH", "/api/providers/corp", m{"enabled": true}, nil, p.admin), 200, "")
	p.expect(p.groupBinding("group:corp:ops", rbac.RoleAdmin, m{"kind": "all"}), 201, "")
	am := p.custom("authman", "Auth manager", []rbac.Perm{rbac.AuthManage})
	evil := idptest.NewOIDC(t)
	evil.Groups["me"] = []string{"ops"}
	for name, body := range map[string]m{
		"issuer":   {"issuer": evil.URL, "clientId": evil.ClientID, "clientSecret": evil.Secret},
		"clientId": {"clientId": "other"},
		"secret":   {"clientSecret": "another-secret-value"},
		"scopes":   {"scopes": []string{"openid", "email"}},
		"domains":  {"allowedEmailDomains": []string{"example.org"}},
	} {
		p.expect(p.do("PATCH", "/api/providers/corp", body, nil, am), 403, "forbidden")
		_ = name
	}
	if s, _, _ := p.visit("corp", func(a string) string { return evil.Authorize(t, a, "me") }); s != "" {
		t.Fatalf("the swapped issuer logged in")
	}
	// the same change by the Super admin (the same issuer, so the hidden binding is still under the owner's eye)
	p.expect(p.do("PATCH", "/api/providers/corp", m{"scopes": []string{"openid", "email"}}, nil, p.admin), 200, "")
}

// The lockout rule counts a provider's Super admins only while they can log in: a change that locks them out needs the check too.
func TestIdentityChangeOfAnEnabledProviderRunsTheLockoutCheck(t *testing.T) {
	p := newProvWorld(t)
	const boss = "100000000000001"
	p.disc.Members[boss] = true
	bs, _ := p.discordLogin(boss)
	p.expect(p.do("POST", "/api/users/"+p.idOf(bs)+"/bindings", superAll(), nil, p.admin), 201, "")
	bs, _ = p.discordLogin(boss)
	adminID := p.userID("admin")
	for _, b := range jm(t, p.do("GET", "/api/users/"+adminID, nil, nil, p.admin))["bindings"].([]any) {
		p.expect(p.do("DELETE", fmt.Sprintf("/api/bindings/%d", int(b.(m)["id"].(float64))), nil, nil, bs), 204, "")
	}
	am := p.custom("authman", "Auth manager", []rbac.Perm{rbac.AuthManage})
	p.expect(p.do("PATCH", "/api/providers/discord", m{"enabled": false}, nil, am), 409, "lockout")
	for _, body := range []m{{"guildId": "900000000000009"}, {"clientSecret": "a-wrong-secret-value"}, {"clientId": "999999999"}} {
		p.expect(p.do("PATCH", "/api/providers/discord", body, nil, am), 409, "lockout")
	}
	// a login still works for the boss: nothing was changed by the refused calls
	if _, loc := p.discordLogin(boss); strings.Contains(loc, "error") {
		t.Fatalf("login after the refused changes: %s", loc)
	}
	// a second Super admin who does not depend on the provider lifts the block
	p.expect(p.do("POST", "/api/users/"+adminID+"/bindings", superAll(), nil, bs), 201, "")
	p.expect(p.do("PATCH", "/api/providers/discord", m{"clientSecret": "rotated-secret-value"}, nil, am), 200, "")
}

func TestAnOidcProviderIdentityChangeIsAlsoCheckedForLockout(t *testing.T) {
	p := newProvWorld(t)
	bs, _ := p.oidcLogin("boss")
	p.expect(p.do("POST", "/api/users/"+p.idOf(bs)+"/bindings", superAll(), nil, p.admin), 201, "")
	bs, _ = p.oidcLogin("boss")
	adminID := p.userID("admin")
	for _, b := range jm(t, p.do("GET", "/api/users/"+adminID, nil, nil, p.admin))["bindings"].([]any) {
		p.expect(p.do("DELETE", fmt.Sprintf("/api/bindings/%d", int(b.(m)["id"].(float64))), nil, nil, bs), 204, "")
	}
	am := p.custom("authman", "Auth manager", []rbac.Perm{rbac.AuthManage})
	p.expect(p.do("PATCH", "/api/providers/keycloak", m{"allowedEmailDomains": []string{"nowhere.invalid"}}, nil, am), 409, "lockout")
	p.expect(p.do("PATCH", "/api/providers/keycloak", m{"name": "Renamed"}, nil, am), 200, "")
}

// ---- I3: a provider that is not usable does not keep or make sessions ----

func TestDisableDuringTheCallbackLeavesNoSession(t *testing.T) {
	p := newProvWorld(t)
	vs, _ := p.oidcLogin("v")
	p.expect(p.do("POST", "/api/users/"+p.idOf(vs)+"/bindings", m{"roleId": rbac.RoleViewer, "scope": m{"kind": "all"}}, nil, p.admin), 201, "")
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	rec := &recorder{hook: func(r *http.Request) {
		if r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/token") {
			once.Do(func() { close(entered); <-release }) // a slow provider
		}
	}}
	p.idp.HTTP = &http.Client{Transport: rec, Timeout: 10 * time.Second}
	done := make(chan [2]string)
	go func() { s, l := p.oidcLogin("v"); done <- [2]string{s, l} }()
	<-entered
	p.expect(p.do("PATCH", "/api/providers/keycloak", m{"enabled": false}, nil, p.admin), 200, "")
	close(release)
	got := <-done
	if got[0] != "" {
		t.Fatalf("a session was made after the provider was disabled: %s", got[1])
	}
	if got[1] != "/login?error=disabled" {
		t.Errorf("location %q", got[1])
	}
}

func TestSessionsOfAnUnusableProviderAreRefused(t *testing.T) {
	p := newProvWorld(t)
	vs, _ := p.oidcLogin("v")
	p.expect(p.do("POST", "/api/users/"+p.idOf(vs)+"/bindings", m{"roleId": rbac.RoleViewer, "scope": m{"kind": "all"}}, nil, p.admin), 201, "")
	vs, _ = p.oidcLogin("v")
	p.expect(p.do("GET", "/api/auth/me", nil, nil, vs), 200, "")
	// the provider goes away behind the API's back (another path, a race): the session no longer counts
	if _, err := p.idp.Update("keycloak", idp.Input{Enabled: new(bool)}); err != nil {
		t.Fatal(err)
	}
	p.expect(p.do("GET", "/api/auth/me", nil, nil, vs), 401, "unauthorized")
	on := true
	p.idp.Update("keycloak", idp.Input{Enabled: &on})
	p.expect(p.do("GET", "/api/auth/me", nil, nil, vs), 200, "")
	pu := p.idp.PublicURL
	p.idp.PublicURL = ""
	p.expect(p.do("GET", "/api/auth/me", nil, nil, vs), 401, "unauthorized")
	p.idp.PublicURL = pu
	if err := p.idp.Delete("keycloak"); err != nil {
		t.Fatal(err)
	}
	p.expect(p.do("GET", "/api/auth/me", nil, nil, vs), 401, "unauthorized")
}

// ---- I4: no group-bound role that is Super admin in all but name ----

func TestSuperAdminEquivalentRoleCannotGoToAGroup(t *testing.T) {
	p := newProvWorld(t)
	var all []rbac.Perm
	for _, c := range rbac.Catalogue {
		all = append(all, c.Perm)
	}
	r, err := p.rbac.CreateRole(nil, "Everything", all)
	if err != nil {
		t.Fatal(err)
	}
	p.expect(p.groupBinding("group:keycloak:ops", r.ID, m{"kind": "all"}), 409, "group_super_admin")
	p.expect(p.groupBinding("discord:"+p.disc.GuildID+":"+p.disc.GuildID, r.ID, m{"kind": "all"}), 409, "group_super_admin")
	// a role one permission short may go to a group ...
	short, _ := p.rbac.CreateRole(nil, "Nearly", all[:len(all)-1])
	p.expect(p.groupBinding("group:keycloak:ops", short.ID, m{"kind": "all"}), 201, "")
	// ... but cannot be edited up to the full set while it is bound to one
	p.expect(p.do("PATCH", "/api/roles/"+short.ID, m{"permissions": permNames(all)}, nil, p.admin), 409, "group_super_admin")
	// the escalation of the review: the member cannot make itself a direct Super admin through a group-bound role
	p.oidc.Groups["op"] = []string{"ops"}
	s, _ := p.oidcLogin("op")
	p.expect(p.do("POST", "/api/users/"+p.idOf(s)+"/bindings", superAll(), nil, s), 403, "forbidden")
	// directly bound to a user it stays possible (the owner's own decision)
	free, _ := p.rbac.CreateRole(nil, "Free", all)
	p.expect(p.do("POST", "/api/users/"+p.userID("admin")+"/bindings", m{"roleId": free.ID, "scope": m{"kind": "all"}}, nil, p.admin), 201, "")
}

func permNames(ps []rbac.Perm) []string {
	out := make([]string, len(ps))
	for i, x := range ps {
		out[i] = string(x)
	}
	return out
}

// ---- M0, M1, M2: what the provider last said, outages, slow providers ----

func TestADefinitiveRefusalMeansTheAccountCannotLogIn(t *testing.T) {
	p := newProvWorld(t)
	const boss = "100000000000001"
	p.disc.Members[boss] = true
	bs, _ := p.discordLogin(boss)
	id := p.idOf(bs)
	p.expect(p.do("POST", "/api/users/"+id+"/bindings", superAll(), nil, p.admin), 201, "")
	if !p.au.CanLogIn(id) {
		t.Fatal("setup")
	}
	delete(p.disc.Members, boss) // the boss leaves the guild
	p.advance(idp.RefreshEvery + time.Minute)
	p.idp.Sweep(t.Context())
	if p.au.CanLogIn(id) {
		t.Fatal("an account the provider refused still counts as able to log in")
	}
	// the refusal lasts across a restart of the service (stored)
	box, _ := idp.NewBoxFromKey(make([]byte, 32))
	again, err := idp.New(p.st, box, p.idp.PublicURL)
	if err != nil {
		t.Fatal(err)
	}
	if !again.Refused(id) {
		t.Fatal("the refusal is not stored")
	}
	// a good login clears it
	p.disc.Members[boss] = true
	p.discordLogin(boss)
	if !p.au.CanLogIn(id) {
		t.Fatal("a successful login does not clear the refusal")
	}
}

func TestRefreshResumesAfterALongOutage(t *testing.T) {
	p := newProvWorld(t)
	vs, _ := p.oidcLogin("d")
	p.expect(p.do("POST", "/api/users/"+p.idOf(vs)+"/bindings", m{"roleId": rbac.RoleViewer, "scope": m{"kind": "all"}}, nil, p.admin), 201, "")
	vs, _ = p.oidcLogin("d")
	p.oidc.RefreshFail, p.oidc.RefreshError = 503, "temporarily_unavailable"
	for i := 0; i < 60; i++ { // five hours of sweeps, longer than the grace
		p.advance(5 * time.Minute)
		p.idp.Sweep(t.Context())
	}
	calls := func() int {
		n := 0
		for _, c := range p.oidc.Calls {
			if c == "refresh_token" {
				n++
			}
		}
		return n
	}
	during := calls()
	// the account is deprovisioned at the provider while it is down: its refresh token is now refused
	p.oidc.RefreshFail, p.oidc.RefreshError = 400, "invalid_grant"
	for i := 0; i < 24; i++ {
		p.advance(5 * time.Minute)
		p.idp.Sweep(t.Context())
	}
	if calls() == during {
		t.Fatal("no refresh is attempted after the outage")
	}
	p.expect(p.do("GET", "/api/auth/me", nil, nil, vs), 401, "unauthorized")
}

// One provider that does not answer must not hold the refreshes of the others back.
func TestASlowProviderDoesNotDelayTheOthers(t *testing.T) {
	p := newProvWorld(t)
	const user = "100000000000007"
	p.disc.Members[user] = true
	p.oidcLogin("slow-one")
	p.discordLogin(user)
	release := make(chan struct{})
	discordRefreshed := make(chan struct{})
	var once sync.Once
	rec := &recorder{hook: func(r *http.Request) {
		if r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/oauth2/token") {
			once.Do(func() { close(discordRefreshed) })
		}
		if r.Method == "POST" && r.URL.Host == strings.TrimPrefix(p.oidc.URL, "http://") && strings.HasSuffix(r.URL.Path, "/token") {
			select { // keycloak stalls until the Discord refresh went through
			case <-discordRefreshed:
			case <-time.After(5 * time.Second):
			}
			<-release
		}
	}}
	p.idp.HTTP = &http.Client{Transport: rec, Timeout: 10 * time.Second}
	p.advance(idp.RefreshEvery + time.Minute)
	done := make(chan struct{})
	go func() { p.idp.Sweep(t.Context()); close(done) }()
	select {
	case <-discordRefreshed:
	case <-time.After(3 * time.Second):
		t.Fatal("the Discord refresh waited for the stalled provider")
	}
	close(release)
	<-done
}

// ---- M5, M7, M8, M9, M10, M11, M13, M14 ----

func TestWaitingAccountsExpireAfterThirtyDays(t *testing.T) {
	p := newProvWorld(t)
	p.oidcLogin("newcomer")
	vs, _ := p.oidcLogin("kept")
	keep := p.idOf(vs)
	p.expect(p.do("POST", "/api/users/"+keep+"/bindings", m{"roleId": rbac.RoleViewer, "scope": m{"kind": "all"}}, nil, p.admin), 201, "")
	before := len(jmList(t, p.expect(p.do("GET", "/api/users", nil, nil, p.admin), 200, "")))
	// both accounts are older than 30 days; only the one without a grant goes
	old := time.Now().AddDate(0, 0, -31).UTC().Format("2006-01-02T15:04:05Z")
	p.st.DB.Exec(`UPDATE users SET created_at=? WHERE provider<>'local'`, old)
	p.srv.purgeWaiting()
	users := jmList(t, p.expect(p.do("GET", "/api/users", nil, nil, p.admin), 200, ""))
	if len(users) != before-1 {
		t.Fatalf("users %d -> %d", before, len(users))
	}
	for _, u := range users {
		if u["id"] == keep {
			goto kept
		}
	}
	t.Fatal("an account with access was removed")
kept:
	if rows := p.auditRows(audit.UserDelete); len(rows) == 0 || !strings.Contains(rows[len(rows)-1].Detail, "waiting") {
		t.Fatalf("no audit row for the removal: %v", rows)
	}
}

func TestProviderIDDiscordIsReservedForDiscord(t *testing.T) {
	p := newProvWorld(t)
	p.expect(p.do("DELETE", "/api/providers/discord", nil, nil, p.admin), 204, "")
	p.expect(p.do("POST", "/api/providers", m{"id": "discord", "kind": "oidc", "name": "Fake", "issuer": p.oidc.URL, "clientId": "c", "clientSecret": "s"}, nil, p.admin), 400, "bad_request")
	// Discord can be set up again: its subjects carry the guild, not the provider id
	p.expect(p.do("POST", "/api/providers", m{"kind": "discord", "name": "Discord", "clientId": p.disc.ClientID, "clientSecret": p.disc.Secret, "guildId": p.disc.GuildID}, nil, p.admin), 201, "")
}

func TestFlowCookieIsHostPrefixedOverHTTPS(t *testing.T) {
	p := newProvWorld(t)
	r, _ := http.NewRequest("GET", "/", nil)
	if c := p.srv.flowCookie(r, "x", 60); c.Name != idp.CookieName || c.Secure {
		t.Fatalf("over http: %+v", c)
	}
	p.idp.PublicURL = "https://panel.example.org"
	c := p.srv.flowCookie(r, "x", 60)
	if c.Name != "__Host-"+idp.CookieName || !c.Secure || c.Path != "/" || c.Domain != "" || !c.HttpOnly {
		t.Fatalf("over https: %+v", c)
	}
}

func TestProviderSessionWithoutARefreshTokenIsShort(t *testing.T) {
	p := newProvWorld(t)
	p.oidc.NoRefresh = true
	s, _ := p.oidcLogin("short")
	_ = s
	var created, expires string
	if err := p.st.DB.QueryRow(`SELECT created_at,expires_at FROM auth_sessions WHERE user_id IN (SELECT id FROM users WHERE provider='keycloak') ORDER BY created_at DESC LIMIT 1`).Scan(&created, &expires); err != nil {
		t.Fatal(err)
	}
	c, e := parseT(created), parseT(expires)
	if d := e.Sub(c); d > 8*time.Hour+time.Minute || d < 7*time.Hour {
		t.Fatalf("session lifetime %s", d)
	}
	p.oidc.NoRefresh = false
	p.st.DB.Exec(`DELETE FROM auth_sessions WHERE user_id IN (SELECT id FROM users WHERE provider='keycloak')`)
	p.oidcLogin("long")
	p.st.DB.QueryRow(`SELECT created_at,expires_at FROM auth_sessions WHERE user_id IN (SELECT id FROM users WHERE provider='keycloak') ORDER BY created_at DESC LIMIT 1`).Scan(&created, &expires)
	if d := parseT(expires).Sub(parseT(created)); d < 24*time.Hour {
		t.Fatalf("a session with a refresh token: %s", d)
	}
}

func parseT(s string) time.Time {
	t, _ := time.Parse("2006-01-02T15:04:05Z", s)
	return t
}

func TestPendingDiscordMemberIsNotInTheGuild(t *testing.T) {
	p := newProvWorld(t)
	const u = "100000000000042"
	p.disc.Members[u] = true
	p.disc.Pending[u] = true
	if s, loc := p.discordLogin(u); s != "" || loc != "/login?error=not_in_guild" {
		t.Fatalf("pending member: %q %q", s, loc)
	}
	p.disc.Pending[u] = false
	if s, _ := p.discordLogin(u); s == "" {
		t.Fatal("a member who passed screening was refused")
	}
	// a member who falls back into screening loses access at the next refresh
	p.disc.Pending[u] = true
	p.advance(idp.RefreshEvery + time.Minute)
	p.idp.Sweep(t.Context())
	acct, _ := p.au.FindProviderUser("discord", u)
	if p.idp.Groups(acct.ID) != nil {
		t.Fatalf("groups of a pending member: %v", p.idp.Groups(acct.ID))
	}
}

// M2: an open stream does not outlive the groups it was opened with, whether or not the refresher has run.
func TestStreamEndsWhenTheGroupsOfItsUserLapse(t *testing.T) {
	old := pingEvery
	pingEvery = 100 * time.Millisecond
	t.Cleanup(func() { pingEvery = old })
	p := newProvWorld(t)
	p.oidc.Groups["op"] = []string{"viewers"}
	p.expect(p.groupBinding("group:keycloak:viewers", rbac.RoleViewer, m{"kind": "all"}), 201, "")
	s, _ := p.oidcLogin("op")
	req, _ := http.NewRequest("GET", p.ts.URL+"/api/events", nil)
	req.AddCookie(&http.Cookie{Name: CookieName, Value: s})
	resp, err := (&http.Client{}).Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("stream: %v %v", resp, err)
	}
	defer resp.Body.Close()
	done := make(chan struct{})
	go func() { io.Copy(io.Discard, resp.Body); close(done) }()
	select {
	case <-done:
		t.Fatal("the stream ended on its own")
	case <-time.After(500 * time.Millisecond):
	}
	p.advance(idp.RefreshEvery + idp.Grace + time.Minute) // the groups lapse by the clock; no sweep runs
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("the stream kept running with groups that no longer count")
	}
}
