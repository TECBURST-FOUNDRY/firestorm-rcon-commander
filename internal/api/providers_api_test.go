// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/audit"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/idp"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/idp/idptest"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
)

// provWorld is the world plus a fake OIDC provider (Keycloak) and a fake Discord, both configured and enabled through the API.
type provWorld struct {
	*world
	oidc    *idptest.OIDC
	disc    *idptest.Discord
	mu      sync.Mutex
	clock   time.Time
	logs    *bytes.Buffer
	secrets []string
}

func newProvWorld(t *testing.T) *provWorld {
	t.Helper()
	logs := &bytes.Buffer{}
	log.SetOutput(logs)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	w := newWorld(t)
	p := &provWorld{world: w, oidc: idptest.NewOIDC(t), disc: idptest.NewDiscord(t), clock: time.Now(), logs: logs}
	p.idp.Now = func() time.Time { p.mu.Lock(); defer p.mu.Unlock(); return p.clock }
	p.idp.DiscordAuthURL, p.idp.DiscordTokenURL, p.idp.DiscordAPIURL = p.disc.URL+"/oauth2/authorize", p.disc.URL+"/api/oauth2/token", p.disc.URL+"/api/v10"
	p.secrets = []string{p.oidc.Secret, p.disc.Secret}
	w.expect(w.do("POST", "/api/providers", m{"id": "keycloak", "kind": "oidc", "name": "Keycloak", "issuer": p.oidc.URL, "clientId": p.oidc.ClientID, "clientSecret": p.oidc.Secret, "scopes": []string{"openid", "profile", "email"}}, nil, w.admin), 201, "")
	w.expect(w.do("PATCH", "/api/providers/keycloak", m{"enabled": true}, nil, w.admin), 200, "")
	w.expect(w.do("POST", "/api/providers", m{"kind": "discord", "name": "Discord", "clientId": p.disc.ClientID, "clientSecret": p.disc.Secret, "guildId": p.disc.GuildID}, nil, w.admin), 201, "")
	w.expect(w.do("PATCH", "/api/providers/discord", m{"enabled": true}, nil, w.admin), 200, "")
	return p
}

func (p *provWorld) advance(d time.Duration) { p.mu.Lock(); p.clock = p.clock.Add(d); p.mu.Unlock() }

// get is a request with extra cookies (the flow cookie) and no session unless one is given.
func (e *testEnv) rawGet(path string, session string, cookies ...*http.Cookie) resp {
	e.t.Helper()
	req, _ := http.NewRequest("GET", e.ts.URL+path, nil)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	if session != "" {
		req.AddCookie(&http.Cookie{Name: CookieName, Value: session})
	}
	r, err := e.cl.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer r.Body.Close()
	var buf bytes.Buffer
	buf.ReadFrom(r.Body)
	return resp{r.StatusCode, buf.Bytes(), r.Header}
}

func cookieNamed(r resp, name string) string {
	for _, c := range r.H.Values("Set-Cookie") {
		if strings.HasPrefix(c, name+"=") {
			return strings.TrimPrefix(strings.SplitN(c, ";", 2)[0], name+"=")
		}
	}
	return ""
}

// visit is one browser login: the link, the provider, the callback. authorize turns the authorization URL into a
// code. It returns the session cookie ("" = none) and where the callback sent the browser.
func (p *provWorld) visit(provider string, authorize func(authURL string) string) (session, location string, cb resp) {
	p.t.Helper()
	st := p.rawGet("/api/auth/start?provider="+provider, "")
	if st.Code != 302 || strings.HasPrefix(st.H.Get("Location"), "/login") {
		return "", st.H.Get("Location"), st
	}
	auth := st.H.Get("Location")
	flow := cookieNamed(st, idp.CookieName)
	cookieLine := strings.Join(st.H.Values("Set-Cookie"), "|")
	if !strings.Contains(cookieLine, "SameSite=Lax") || !strings.Contains(cookieLine, "HttpOnly") {
		p.t.Fatalf("flow cookie flags: %s", cookieLine)
	}
	u, _ := url.Parse(auth)
	code := authorize(auth)
	// the browser lands where the provider was told to send it (the redirect_uri of the request)
	ru, _ := url.Parse(u.Query().Get("redirect_uri"))
	cb = p.rawGet(ru.Path+"?code="+url.QueryEscape(code)+"&state="+url.QueryEscape(u.Query().Get("state")), "", &http.Cookie{Name: idp.CookieName, Value: flow})
	return cookieNamed(cb, CookieName), cb.H.Get("Location"), cb
}

func (p *provWorld) oidcLogin(sub string) (session, location string) {
	p.t.Helper()
	s, l, _ := p.visit("keycloak", func(a string) string { return p.oidc.Authorize(p.t, a, sub) })
	return s, l
}

func (p *provWorld) discordLogin(user string) (session, location string) {
	p.t.Helper()
	s, l, _ := p.visit("discord", func(a string) string { return p.disc.Authorize(p.t, a, user) })
	return s, l
}

func (p *provWorld) meOf(session string) m {
	return jm(p.t, p.expect(p.do("GET", "/api/auth/me", nil, nil, session), 200, ""))
}

func (p *provWorld) groupBinding(subject, role string, sc m) resp {
	return p.do("POST", "/api/group-bindings", m{"subject": subject, "roleId": role, "scope": sc}, nil, p.admin)
}

// ---- configuration ----

func TestProviderConfigNeverReturnsOrLogsTheSecret(t *testing.T) {
	p := newProvWorld(t)
	r := p.expect(p.do("GET", "/api/providers", nil, nil, p.admin), 200, "")
	body := string(r.Body)
	for _, s := range p.secrets {
		if strings.Contains(body, s) {
			t.Fatalf("the list holds a secret: %s", body)
		}
	}
	list := jm(t, r)["providers"].([]any)
	if len(list) != 2 || list[0].(m)["clientSecretSet"] != true {
		t.Fatalf("flag: %s", body)
	}
	// replacing it: still no echo; audit says only that it was replaced
	r = p.expect(p.do("PATCH", "/api/providers/keycloak", m{"clientSecret": "brand-new-secret-value"}, nil, p.admin), 200, "")
	if strings.Contains(string(r.Body), "brand-new-secret-value") {
		t.Fatal("new secret echoed")
	}
	p.secrets = append(p.secrets, "brand-new-secret-value")
	for _, row := range p.auditRows(audit.ProviderUpdate) {
		for _, s := range p.secrets {
			if strings.Contains(row.Detail+row.Target, s) {
				t.Fatalf("audit row holds a secret: %+v", row)
			}
		}
	}
	if rows := p.auditRows(audit.ProviderCreate); len(rows) != 2 {
		t.Fatalf("create rows: %v", rows)
	}
	// the public list has names only
	pub := p.rawGet("/api/auth/providers", "")
	var lp struct {
		Local     bool
		Providers []m
	}
	json.Unmarshal(pub.Body, &lp)
	if pub.Code != 200 || !lp.Local || len(lp.Providers) != 2 || strings.Contains(string(pub.Body), p.oidc.URL) || strings.Contains(string(pub.Body), "clientId") {
		t.Fatalf("public list: %d %s", pub.Code, pub.Body)
	}
	// the database stores it encrypted
	var sealed string
	p.st.DB.QueryRow(`SELECT secret_enc FROM providers WHERE id='keycloak'`).Scan(&sealed)
	if sealed == "" || strings.Contains(sealed, "brand-new-secret-value") {
		t.Fatal("not encrypted")
	}
	// a secret that crosses the logs is a failure whatever caused it
	p.oidcLogin("sub-x")
	for _, s := range p.secrets {
		if strings.Contains(p.logs.String(), s) {
			t.Fatalf("log holds a secret:\n%s", p.logs.String())
		}
	}
}

func TestProviderRoutesNeedAuthManage(t *testing.T) {
	p := newProvWorld(t)
	rbacOnly := p.custom("rbacman", "RBAC manager", []rbac.Perm{rbac.RBACManage, rbac.UsersManage})
	for _, c := range []string{p.viewer, p.mod, rbacOnly} {
		p.expect(p.do("GET", "/api/providers", nil, nil, c), 403, "forbidden")
		p.expect(p.do("POST", "/api/providers", m{"kind": "discord"}, nil, c), 403, "forbidden")
		p.expect(p.do("PATCH", "/api/providers/keycloak", m{"enabled": false}, nil, c), 403, "forbidden")
		p.expect(p.do("DELETE", "/api/providers/keycloak", nil, nil, c), 403, "forbidden")
		p.expect(p.do("POST", "/api/providers/keycloak/test", nil, nil, c), 403, "forbidden")
		p.expect(p.do("PUT", "/api/auth/local-login", m{"enabled": false}, nil, c), 403, "forbidden")
	}
	// auth.manage alone does not open the bindings
	am := p.custom("authman", "Auth manager", []rbac.Perm{rbac.AuthManage})
	p.expect(p.do("GET", "/api/providers", nil, nil, am), 200, "")
	p.expect(p.do("GET", "/api/group-bindings", nil, nil, am), 403, "forbidden")
}

func TestPublicURLIsRequiredForProviderLogin(t *testing.T) {
	p := newProvWorld(t)
	p.idp.PublicURL = ""
	st := p.rawGet("/api/auth/start?provider=keycloak", "")
	if st.Code != 302 || st.H.Get("Location") != "/login?error=no_public_url" {
		t.Fatalf("%d %s", st.Code, st.H.Get("Location"))
	}
	if r := p.rawGet("/api/auth/providers", ""); strings.Contains(string(r.Body), "Keycloak") {
		t.Fatal("a provider is offered without a public URL")
	}
	p.expect(p.do("PATCH", "/api/providers/keycloak", m{"enabled": true}, nil, p.admin), 409, "public_url_required")
}

// ---- login ----

func TestOIDCLoginMakesAWaitingUserThatAdminsCanGrant(t *testing.T) {
	p := newProvWorld(t)
	p.oidc.Groups["sub-ann"] = []string{"nobody"}
	sess, loc := p.oidcLogin("sub-ann")
	if sess == "" || loc != "/" {
		t.Fatalf("login: %q %q", sess, loc)
	}
	me := p.meOf(sess)
	if me["waiting"] != true || me["provider"] != "keycloak" || len(me["servers"].(m)) != 0 || len(me["globalPermissions"].([]any)) != 0 {
		t.Fatalf("waiting user: %v", me)
	}
	// it sees nothing and cannot do anything
	p.expect(p.do("GET", "/api/servers/"+p.eu1, nil, nil, sess), 404, "not_found")
	p.expect(p.do("GET", "/api/users", nil, nil, sess), 403, "forbidden")
	p.expect(p.do("GET", "/api/providers", nil, nil, sess), 403, "forbidden")
	// admins see it as waiting
	var found m
	for _, u := range jmList(t, p.expect(p.do("GET", "/api/users", nil, nil, p.admin), 200, "")) {
		if u["provider"] == "keycloak" {
			found = u
		}
	}
	if found == nil || found["status"] != "waiting" {
		t.Fatalf("the list: %v", found)
	}
	// ... and grant access with a binding; the waiting session ends, the next login has access
	id := found["id"].(string)
	p.expect(p.do("POST", "/api/users/"+id+"/bindings", m{"roleId": rbac.RoleViewer, "scope": m{"kind": "all"}}, nil, p.admin), 201, "")
	p.expect(p.do("GET", "/api/auth/me", nil, nil, sess), 401, "")
	sess2, _ := p.oidcLogin("sub-ann")
	me = p.meOf(sess2)
	if me["waiting"] != false || len(me["servers"].(m)) != 3 {
		t.Fatalf("after grant: %v", me)
	}
	// the same person is the same account: nothing new was made
	n := 0
	for _, u := range jmList(t, p.expect(p.do("GET", "/api/users", nil, nil, p.admin), 200, "")) {
		if u["provider"] == "keycloak" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%d accounts for one identity", n)
	}
	if rows := p.auditRows(audit.ProviderLogin); len(rows) != 2 {
		t.Fatalf("login rows: %v", rows)
	}
	// provider accounts have no password and no invite
	p.expect(p.do("POST", "/api/users/"+id+"/invite", nil, nil, p.admin), 409, "provider_user")
	p.expect(p.do("POST", "/api/auth/login", m{"username": jm(t, p.do("GET", "/api/users/"+id, nil, nil, p.admin))["username"], "password": ""}, nil, ""), 401, "invalid_credentials")
	p.expect(p.do("POST", "/api/auth/password", m{"current": "", "next": "a-new-long-enough-pass"}, nil, sess2), 409, "provider_user")
}

func jmList(t *testing.T, r resp) []m {
	t.Helper()
	var out []m
	if err := json.Unmarshal(r.Body, &out); err != nil {
		t.Fatal(err, string(r.Body))
	}
	return out
}

func TestNoLinkingByEmailOrName(t *testing.T) {
	p := newProvWorld(t)
	// a local account named like the visitor, with the visitor's e-mail
	p.newUser("ann", rbac.RoleAdmin, rbac.AllScope)
	p.oidc.Email = "ann@example.org"
	sess, _ := p.oidcLogin("someone-else")
	me := p.meOf(sess)
	if me["waiting"] != true || me["user"] == "ann" {
		t.Fatalf("a login took over a local account: %v", me)
	}
	// a provider cannot claim the break-glass name either
	if strings.EqualFold(me["user"].(string), "admin") || !strings.HasPrefix(me["user"].(string), "keycloak-") {
		t.Fatalf("generated name: %v", me["user"])
	}
}

func TestStateReplayAndErrorsNeverGrantASession(t *testing.T) {
	p := newProvWorld(t)
	before := len(jmList(t, p.expect(p.do("GET", "/api/users", nil, nil, p.admin), 200, "")))
	st := p.rawGet("/api/auth/start?provider=keycloak", "")
	flow := cookieNamed(st, idp.CookieName)
	u, _ := url.Parse(st.H.Get("Location"))
	code := p.oidc.Authorize(t, st.H.Get("Location"), "s1")
	good := "/api/auth/callback/keycloak?code=" + code + "&state=" + url.QueryEscape(u.Query().Get("state"))
	fc := &http.Cookie{Name: idp.CookieName, Value: flow}
	// wrong state, then the right one is gone too (no second guess)
	if r := p.rawGet("/api/auth/callback/keycloak?code="+code+"&state=forged", "", fc); r.H.Get("Location") != "/login?error=state" || cookieNamed(r, CookieName) != "" {
		t.Fatalf("forged state: %v", r.H)
	}
	if r := p.rawGet(good, "", fc); r.H.Get("Location") != "/login?error=state" || cookieNamed(r, CookieName) != "" {
		t.Fatalf("retry after a wrong state: %v", r.H)
	}
	// no cookie: another browser cannot complete this login
	st = p.rawGet("/api/auth/start?provider=keycloak", "")
	u, _ = url.Parse(st.H.Get("Location"))
	code = p.oidc.Authorize(t, st.H.Get("Location"), "s1")
	if r := p.rawGet("/api/auth/callback/keycloak?code="+code+"&state="+url.QueryEscape(u.Query().Get("state")), ""); r.H.Get("Location") != "/login?error=state" {
		t.Fatalf("no cookie: %v", r.H)
	}
	// replay of a good callback
	st = p.rawGet("/api/auth/start?provider=keycloak", "")
	u, _ = url.Parse(st.H.Get("Location"))
	code = p.oidc.Authorize(t, st.H.Get("Location"), "s1")
	fc = &http.Cookie{Name: idp.CookieName, Value: cookieNamed(st, idp.CookieName)}
	cbURL := "/api/auth/callback/keycloak?code=" + code + "&state=" + url.QueryEscape(u.Query().Get("state"))
	if r := p.rawGet(cbURL, "", fc); r.H.Get("Location") != "/" || cookieNamed(r, CookieName) == "" {
		t.Fatalf("first callback: %v", r.H)
	}
	if r := p.rawGet(cbURL, "", fc); r.H.Get("Location") != "/login?error=state" || cookieNamed(r, CookieName) != "" {
		t.Fatalf("replayed callback: %v", r.H)
	}
	// bad tokens: nothing is created, nothing signed in
	for name, mod := range map[string]func(){
		"nonce":    func() { p.oidc.Nonce = "x" },
		"issuer":   func() { p.oidc.Issuer = "https://evil.example.org" },
		"audience": func() { p.oidc.Audience = "other" },
		"expired":  func() { p.oidc.ExpiresIn = -time.Hour },
	} {
		p.oidc.Nonce, p.oidc.Issuer, p.oidc.Audience, p.oidc.ExpiresIn = "", "", "", 0
		mod()
		s, loc := p.oidcLogin("bad-" + name)
		if s != "" || loc != "/login?error=token" {
			t.Fatalf("%s: session %q, %s", name, s, loc)
		}
	}
	p.oidc.Nonce, p.oidc.Issuer, p.oidc.Audience, p.oidc.ExpiresIn = "", "", "", 0
	// one account (s1), not one per failed attempt
	after := len(jmList(t, p.expect(p.do("GET", "/api/users", nil, nil, p.admin), 200, "")))
	if after != before+1 {
		t.Fatalf("users %d -> %d", before, after)
	}
	// every failure that got past the state check is a row; none holds provider text
	if rows := p.auditRows(audit.LoginFailed); len(rows) < 4 {
		t.Fatalf("failed rows: %v", rows)
	}
}

func TestDiscordLoginAndNotInGuild(t *testing.T) {
	p := newProvWorld(t)
	p.disc.Members["111111111111"] = true
	p.disc.Roles["111111111111"] = []string{"900000000000001"}
	// not in the guild: no session, no account
	n := len(jmList(t, p.expect(p.do("GET", "/api/users", nil, nil, p.admin), 200, "")))
	s, loc := p.discordLogin("222222222222")
	if s != "" || loc != "/login?error=not_in_guild" {
		t.Fatalf("outsider: %q %s", s, loc)
	}
	if len(jmList(t, p.expect(p.do("GET", "/api/users", nil, nil, p.admin), 200, ""))) != n {
		t.Fatal("an outsider made an account")
	}
	// a member with a role that is bound
	p.expect(p.groupBinding("discord:"+p.disc.GuildID+":900000000000001", rbac.RoleModerator, m{"kind": "tags", "tags": []string{"eu"}}), 201, "")
	s, _ = p.discordLogin("111111111111")
	me := p.meOf(s)
	if me["waiting"] != false || len(me["servers"].(m)) != 2 {
		t.Fatalf("role binding: %v", me)
	}
	srv := me["servers"].(m)
	if _, ok := srv[p.us1]; ok || srv[p.eu1] == nil {
		t.Fatalf("scope: %v", srv)
	}
	// the guild id is @everyone: everybody in the guild
	p.expect(p.groupBinding("discord:"+p.disc.GuildID+":"+p.disc.GuildID, rbac.RoleViewer, m{"kind": "servers", "servers": []string{p.us1}}), 201, "")
	p.expect(p.do("GET", "/api/auth/me", nil, nil, s), 401, "") // the binding ended the session
	s, _ = p.discordLogin("111111111111")
	if _, ok := p.meOf(s)["servers"].(m)[p.us1]; !ok {
		t.Fatal("guild membership binding did not apply")
	}
}

// ---- group bindings ----

func TestGroupBindingEvaluatedFromCurrentGroupsEndsSessionsOnChange(t *testing.T) {
	p := newProvWorld(t)
	p.oidc.Groups["g1"] = []string{"mods"}
	p.oidc.Groups["g2"] = []string{"other"}
	s1, _ := p.oidcLogin("g1")
	s2, _ := p.oidcLogin("g2")
	r := p.expect(p.groupBinding("group:keycloak:mods", rbac.RoleModerator, m{"kind": "tags", "tags": []string{"eu"}}), 201, "")
	bid := int(jm(t, r)["id"].(float64))
	// adding the binding ended the sessions of the holder (g1), not of g2
	p.expect(p.do("GET", "/api/auth/me", nil, nil, s1), 401, "")
	p.expect(p.do("GET", "/api/auth/me", nil, nil, s2), 200, "")
	s1, _ = p.oidcLogin("g1")
	me := p.meOf(s1)
	if len(me["servers"].(m)) != 2 || me["waiting"] != false {
		t.Fatalf("group access: %v", me)
	}
	// an open stream of the holder ends when the binding goes
	done := make(chan struct{})
	go func() { p.sse("/api/events", s1, 3*time.Second); close(done) }()
	time.Sleep(200 * time.Millisecond)
	p.expect(p.do("DELETE", fmt.Sprintf("/api/bindings/%d", bid), nil, nil, p.admin), 204, "")
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("the stream survived the removal of the group binding")
	}
	p.expect(p.do("GET", "/api/auth/me", nil, nil, s1), 401, "")
	s1, _ = p.oidcLogin("g1")
	if p.meOf(s1)["waiting"] != true {
		t.Fatal("access without the binding")
	}
	// a role edit ends the sessions of the group's holders too
	r = p.expect(p.groupBinding("group:keycloak:mods", "viewer", m{"kind": "all"}), 201, "")
	_ = r
	s1, _ = p.oidcLogin("g1")
	rl, err := p.rbac.CreateRole(nil, "Custom", []rbac.Perm{rbac.ServersView})
	if err != nil {
		t.Fatal(err)
	}
	p.expect(p.groupBinding("group:keycloak:mods", rl.ID, m{"kind": "all"}), 201, "")
	p.expect(p.do("GET", "/api/auth/me", nil, nil, s1), 401, "")
	s1, _ = p.oidcLogin("g1")
	p.expect(p.do("PATCH", "/api/roles/"+rl.ID, m{"permissions": []string{"servers.view", "log.view"}}, nil, p.admin), 200, "")
	p.expect(p.do("GET", "/api/auth/me", nil, nil, s1), 401, "")
}

func TestGroupBindingRulesAndGrantCeiling(t *testing.T) {
	p := newProvWorld(t)
	// only group and discord subjects, valid ones, of a provider that exists
	for name, subj := range map[string]string{
		"user":      "user:" + p.userID("mod"),
		"token":     "token:1",
		"plain":     "mods",
		"no group":  "group:keycloak:",
		"padded":    "group:keycloak: mods",
		"control":   "group:keycloak:a\x00b",
		"no prov":   "group:nosuch:mods",
		"local":     "group:local:mods",
		"bad guild": "discord:123:456",
		"wrong gld": "discord:700000000000009:900000000000001",
		"role text": "discord:" + p.disc.GuildID + ":admins",
		"too long":  "group:keycloak:" + strings.Repeat("x", 129),
	} {
		if r := p.groupBinding(subj, rbac.RoleViewer, m{"kind": "all"}); r.Code != 400 {
			t.Errorf("%s accepted: %d %s", name, r.Code, r.Body)
		}
	}
	// Super admin never goes to a group (lockout would depend on the provider)
	p.expect(p.groupBinding("group:keycloak:root", rbac.RoleSuperAdmin, m{"kind": "all"}), 400, "")
	// the grant ceiling holds for group subjects: a manager of eu cannot hand out more than it holds
	rl, _ := p.rbac.CreateRole(nil, "Eu binder", []rbac.Perm{rbac.RBACManage, rbac.ServersView, rbac.PlayersKick})
	binder := p.newUser("binder", "", rbac.Scope{})
	bid := p.userID("binder")
	p.expect(p.do("POST", "/api/users/"+bid+"/bindings", m{"roleId": rl.ID, "scope": m{"kind": "all"}}, nil, p.admin), 201, "")
	binder = p.loginAs("binder", "a-long-enough-pass")
	do := func(role string, sc m) resp {
		return p.do("POST", "/api/group-bindings", m{"subject": "group:keycloak:team", "roleId": role, "scope": sc}, nil, binder)
	}
	p.expect(do(rbac.RoleAdmin, m{"kind": "all"}), 403, "forbidden")     // Admin has more than the binder
	p.expect(do(rbac.RoleModerator, m{"kind": "all"}), 403, "forbidden") // ban, mute... not held
	p.expect(do(rbac.RoleViewer, m{"kind": "all"}), 403, "forbidden")    // log.view, history, bans.view not held
	p.expect(do(rl.ID, m{"kind": "all"}), 201, "")                       // what it holds, it may give
	// and may remove only what it could grant
	adminB := jm(t, p.groupBinding("group:keycloak:team2", rbac.RoleAdmin, m{"kind": "all"}))
	p.expect(p.do("DELETE", fmt.Sprintf("/api/bindings/%d", int(adminB["id"].(float64))), nil, nil, binder), 403, "forbidden")
}

func TestGroupSubjectInheritsIntoManageCeiling(t *testing.T) {
	// a users.manage-only account must not reset or disable an account whose power comes from a group
	p := newProvWorld(t)
	p.oidc.Groups["boss"] = []string{"admins"}
	p.expect(p.groupBinding("group:keycloak:admins", rbac.RoleAdmin, m{"kind": "all"}), 201, "")
	p.oidcLogin("boss")
	var bossID string
	for _, u := range jmList(t, p.expect(p.do("GET", "/api/users", nil, nil, p.admin), 200, "")) {
		if u["provider"] == "keycloak" {
			bossID = u["id"].(string)
		}
	}
	mgr := p.custom("mgr", "Account manager", []rbac.Perm{rbac.UsersManage})
	p.expect(p.do("PATCH", "/api/users/"+bossID, m{"disabled": true}, nil, mgr), 403, "forbidden")
	p.expect(p.do("DELETE", "/api/users/"+bossID, nil, nil, mgr), 403, "forbidden")
	p.expect(p.do("PATCH", "/api/users/"+bossID, m{"disabled": true}, nil, p.admin), 200, "")
}

// ---- lockout ----

func (p *provWorld) providerSuper(sub string) (id, session string) {
	p.t.Helper()
	session, _ = p.oidcLogin(sub)
	for _, u := range jmList(p.t, p.expect(p.do("GET", "/api/users", nil, nil, p.admin), 200, "")) {
		if u["provider"] == "keycloak" && u["username"] == p.meOf(session)["user"] {
			id = u["id"].(string)
		}
	}
	p.expect(p.do("POST", "/api/users/"+id+"/bindings", superAll(), nil, p.admin), 201, "")
	session, _ = p.oidcLogin(sub)
	return id, session
}

func TestLockoutCountsProviderUsersThatCanLogIn(t *testing.T) {
	p := newProvWorld(t)
	adminID := p.userID("admin")
	var adminBinding int
	for _, b := range jm(t, p.do("GET", "/api/users/"+adminID, nil, nil, p.admin))["bindings"].([]any) {
		adminBinding = int(b.(m)["id"].(float64))
	}
	// alone, admin keeps its Super admin binding
	p.expect(p.do("DELETE", fmt.Sprintf("/api/bindings/%d", adminBinding), nil, nil, p.admin), 409, "lockout")
	provID, provSession := p.providerSuper("root")
	// admin may not remove its own (it would lose rbac.manage), but the provider's Super admin can remove it:
	// a Super admin that can log in at a provider counts
	p.expect(p.do("DELETE", fmt.Sprintf("/api/bindings/%d", adminBinding), nil, nil, provSession), 204, "")
	// ... and now the provider is the last one: it cannot be switched off, deleted or its account disabled
	p.expect(p.do("PATCH", "/api/providers/keycloak", m{"enabled": false}, nil, provSession), 409, "lockout")
	p.expect(p.do("DELETE", "/api/providers/keycloak", nil, nil, provSession), 409, "lockout")
	p.expect(p.do("PATCH", "/api/users/"+provID, m{"disabled": true}, nil, provSession), 409, "lockout")
	p.expect(p.do("DELETE", "/api/users/"+provID, nil, nil, provSession), 409, "lockout")
	// without the public URL its account cannot log in: that is not a Super admin that counts
	p.idp.PublicURL = ""
	if p.rbac.SuperAdmins() != 0 {
		t.Fatal("a provider account without a usable provider counts as a Super admin")
	}
	p.idp.PublicURL = p.ts.URL
}

func TestProviderUserWithAUnusableProviderDoesNotCount(t *testing.T) {
	p := newProvWorld(t)
	p.providerSuper("root")
	if p.rbac.SuperAdmins() != 2 {
		t.Fatalf("Super admins that can log in: %d", p.rbac.SuperAdmins())
	}
	p.expect(p.do("PATCH", "/api/providers/keycloak", m{"enabled": false}, nil, p.admin), 200, "")
	if p.rbac.SuperAdmins() != 1 {
		t.Fatalf("a Super admin of a disabled provider counts: %d", p.rbac.SuperAdmins())
	}
	// the local admin cannot be disabled now: nobody else could log in
	p.expect(p.do("PATCH", "/api/users/"+p.userID("admin"), m{"disabled": true}, nil, p.admin), 409, "lockout")
}

// ---- refresh ----

func TestLosingTheGroupEndsAccessAfterTheRefresh(t *testing.T) {
	p := newProvWorld(t)
	p.oidc.Groups["g"] = []string{"mods"}
	p.expect(p.groupBinding("group:keycloak:mods", rbac.RoleModerator, m{"kind": "all"}), 201, "")
	s, _ := p.oidcLogin("g")
	if p.meOf(s)["waiting"] != false {
		t.Fatal("no access with the group")
	}
	done := make(chan struct{})
	go func() { p.sse("/api/events", s, 5*time.Second); close(done) }()
	time.Sleep(200 * time.Millisecond)
	// the provider takes the group away; within the hour the refresh finds out
	p.oidc.Groups["g"] = []string{}
	p.advance(30 * time.Minute)
	p.idp.Sweep(context.Background())
	p.expect(p.do("GET", "/api/auth/me", nil, nil, s), 200, "")
	p.advance(31 * time.Minute)
	p.idp.Sweep(context.Background())
	p.expect(p.do("GET", "/api/auth/me", nil, nil, s), 401, "")
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("the stream outlived the group")
	}
	// the audit log says why
	rows := p.auditRows(audit.ProviderRevoked)
	if len(rows) != 1 || !strings.Contains(rows[0].Detail, "groups changed") {
		t.Fatalf("revocation rows: %+v", rows)
	}
	// the next login has no group, so no access
	s, _ = p.oidcLogin("g")
	if p.meOf(s)["waiting"] != true {
		t.Fatal("access came back")
	}
}

func TestProviderOutageKeepsGroupsOnlyForTheGraceAndNeverGrantsMore(t *testing.T) {
	p := newProvWorld(t)
	p.oidc.Groups["g"] = []string{"mods"}
	p.expect(p.groupBinding("group:keycloak:mods", rbac.RoleModerator, m{"kind": "all"}), 201, "")
	s, _ := p.oidcLogin("g")
	p.oidc.RefreshFail = 503
	p.oidc.Groups["g"] = []string{"mods", "admins"} // a group it gained meanwhile is not taken from a failed refresh
	p.expect(p.groupBinding("group:keycloak:admins", rbac.RoleAdmin, m{"kind": "all"}), 201, "")
	s, _ = p.oidcLogin("g") // (the binding ended the session; the login read both groups)
	p.oidc.Groups["g"] = []string{"mods"}
	p.advance(2 * time.Hour)
	p.idp.Sweep(context.Background())
	p.expect(p.do("GET", "/api/auth/me", nil, nil, s), 200, "") // the outage did not end access within the grace
	p.advance(idp.RefreshEvery + idp.Grace)
	p.idp.Sweep(context.Background())
	p.expect(p.do("GET", "/api/auth/me", nil, nil, s), 401, "")
}

func TestDiscordMemberLeavesGuildLosesAccessAtRefresh(t *testing.T) {
	p := newProvWorld(t)
	p.disc.Members["111111111111"] = true
	p.expect(p.groupBinding("discord:"+p.disc.GuildID+":"+p.disc.GuildID, rbac.RoleViewer, m{"kind": "all"}), 201, "")
	s, _ := p.discordLogin("111111111111")
	if p.meOf(s)["waiting"] != false {
		t.Fatal("no access as a member")
	}
	p.disc.Members["111111111111"] = false // 404 from the member endpoint now
	p.advance(61 * time.Minute)
	p.idp.Sweep(context.Background())
	p.expect(p.do("GET", "/api/auth/me", nil, nil, s), 401, "")
	if s, loc := p.discordLogin("111111111111"); s != "" || loc != "/login?error=not_in_guild" {
		t.Fatalf("left member logged in: %q %s", s, loc)
	}
}

// ---- test login ----

func TestTestLoginShowsIdentityGroupsAndBindingsWithoutASession(t *testing.T) {
	p := newProvWorld(t)
	p.oidc.Groups["me"] = []string{"mods", "unbound"}
	p.expect(p.groupBinding("group:keycloak:mods", rbac.RoleModerator, m{"kind": "tags", "tags": []string{"eu"}}), 201, "")
	users := len(jmList(t, p.expect(p.do("GET", "/api/users", nil, nil, p.admin), 200, "")))
	r := p.expect(p.do("POST", "/api/providers/keycloak/test", nil, nil, p.admin), 200, "")
	authURL := jm(t, r)["url"].(string)
	flow := cookieNamed(r, idp.CookieName)
	u, _ := url.Parse(authURL)
	code := p.oidc.Authorize(t, authURL, "me")
	cb := p.rawGet("/api/auth/callback/keycloak?code="+code+"&state="+url.QueryEscape(u.Query().Get("state")), "", &http.Cookie{Name: idp.CookieName, Value: flow})
	if cb.H.Get("Location") != "/providers?test=keycloak" || cookieNamed(cb, CookieName) != "" {
		t.Fatalf("test callback: %v", cb.H)
	}
	if len(jmList(t, p.expect(p.do("GET", "/api/users", nil, nil, p.admin), 200, ""))) != users {
		t.Fatal("a test login made an account")
	}
	// another admin cannot read it
	other := p.custom("other", "Other auth manager", []rbac.Perm{rbac.AuthManage})
	p.expect(p.do("GET", "/api/providers/test-result", nil, nil, other), 404, "not_found")
	res := jm(t, p.expect(p.do("GET", "/api/providers/test-result", nil, nil, p.admin), 200, ""))
	groups := fmt.Sprint(res["groups"])
	b := res["bindings"].([]any)
	if res["subject"] != "me" || !strings.Contains(groups, "group:keycloak:mods") || !strings.Contains(groups, "group:keycloak:unbound") || len(b) != 1 || b[0].(m)["roleName"] != "Moderator" || res["noAccess"] != false {
		t.Fatalf("result: %v", res)
	}
	// read once
	p.expect(p.do("GET", "/api/providers/test-result", nil, nil, p.admin), 404, "not_found")
	// nothing was stored for the identity: its groups do not count anywhere
	if len(p.idp.Known()) != 0 {
		t.Fatalf("a test login stored groups: %v", p.idp.Known())
	}
	// a test of a Discord outsider shows the reason instead of failing blind
	r = p.expect(p.do("POST", "/api/providers/discord/test", nil, nil, p.admin), 200, "")
	authURL = jm(t, r)["url"].(string)
	u, _ = url.Parse(authURL)
	code = p.disc.Authorize(t, authURL, "999999999999")
	p.rawGet("/api/auth/callback/discord?code="+code+"&state="+url.QueryEscape(u.Query().Get("state")), "", &http.Cookie{Name: idp.CookieName, Value: cookieNamed(r, idp.CookieName)})
	res = jm(t, p.expect(p.do("GET", "/api/providers/test-result", nil, nil, p.admin), 200, ""))
	if res["error"] != "not_in_guild" {
		t.Fatalf("outsider: %v", res)
	}
}

// ---- local login switch ----

func TestLocalLoginSwitchKeepsTheBreakGlassAdmin(t *testing.T) {
	p := newProvWorld(t)
	prov, _ := p.providerSuper("root") // somebody besides admin can administer
	_ = prov
	p.expect(p.do("PUT", "/api/auth/local-login", m{"enabled": false}, nil, p.admin), 200, "")
	// local users are signed out and cannot sign in; the same answer as a wrong password
	p.expect(p.do("GET", "/api/auth/me", nil, nil, p.viewer), 401, "")
	p.expect(p.do("POST", "/api/auth/login", m{"username": "viewer", "password": "a-long-enough-pass"}, nil, ""), 401, "invalid_credentials")
	// the break-glass admin still works, even with its session ended
	c := p.login()
	p.expect(p.do("GET", "/api/auth/me", nil, nil, c), 200, "")
	// the login page learns it
	var lp struct{ Local bool }
	json.Unmarshal(p.rawGet("/api/auth/providers", "").Body, &lp)
	if lp.Local {
		t.Fatal("the login page still offers the password form")
	}
	// provider login still works
	s, loc := p.oidcLogin("root")
	if s == "" || loc != "/" {
		t.Fatalf("provider login with local login off: %q %s", s, loc)
	}
	// no invite can set a password for anybody else
	id := p.userID("viewer")
	r := p.expect(p.do("POST", "/api/users/"+id+"/invite", nil, nil, c), 201, "")
	tok := jm(t, r)["token"].(string)
	if _, ar := p.accept(tok, "another-long-enough-password"); ar.Code != 404 {
		t.Fatalf("invite accepted with local login off: %d %s", ar.Code, ar.Body)
	}
	// back on
	p.expect(p.do("PUT", "/api/auth/local-login", m{"enabled": true}, nil, c), 200, "")
	p.loginAs("viewer", "a-long-enough-pass")
	if rows := p.auditRows(audit.LocalLoginSet); len(rows) != 2 {
		t.Fatalf("audit rows: %v", rows)
	}
}

func TestLocalLoginSwitchIsRefusedWhenNoSuperAdminCouldLogIn(t *testing.T) {
	p := newProvWorld(t)
	// the break-glass admin is disabled: only a local password account could administer, and none would be able to
	adm := p.userID("admin")
	rl, _ := p.rbac.CreateRole(nil, "Auth only", []rbac.Perm{rbac.AuthManage, rbac.UsersManage})
	c := p.newUser("boss", rl.ID, rbac.AllScope)
	boss := p.userID("boss")
	if _, err := p.rbac.AddBinding(rbac.RoleSuperAdmin, rbac.UserSubject(boss), rbac.AllScope); err != nil {
		t.Fatal(err)
	}
	p.rbac.Reload()
	c = p.loginAs("boss", "a-long-enough-pass")
	p.expect(p.do("PATCH", "/api/users/"+adm, m{"disabled": true}, nil, c), 200, "")
	// now boss is the only Super admin and a local account, not break-glass: switching local login off would lock everybody out
	viewer := p.loginAs("viewer", "a-long-enough-pass")
	p.expect(p.do("PUT", "/api/auth/local-login", m{"enabled": false}, nil, c), 409, "lockout")
	if p.au.LocalLoginOff() {
		t.Fatal("the refused change was kept")
	}
	// a refused change ends nobody's session, the actor's included
	p.expect(p.do("GET", "/api/auth/me", nil, nil, viewer), 200, "")
	p.expect(p.do("GET", "/api/auth/me", nil, nil, c), 200, "")
}

func TestProviderAdminActionsAreAudited(t *testing.T) {
	p := newProvWorld(t)
	p.expect(p.do("PATCH", "/api/providers/keycloak", m{"enabled": false}, nil, p.admin), 200, "")
	p.expect(p.do("DELETE", "/api/providers/keycloak", nil, nil, p.admin), 204, "")
	for _, a := range []string{audit.ProviderCreate, audit.ProviderUpdate, audit.ProviderDelete} {
		if len(p.auditRows(a)) == 0 {
			t.Errorf("no %s row", a)
		}
	}
	// a deleted provider cannot be recreated under the same id (group bindings name it)
	p.expect(p.do("POST", "/api/providers", m{"id": "keycloak", "kind": "oidc", "name": "Again", "issuer": p.oidc.URL, "clientId": "c", "clientSecret": "s"}, nil, p.admin), 409, "provider_id_taken")
}

func TestDisablingAProviderEndsItsSessions(t *testing.T) {
	p := newProvWorld(t)
	s, _ := p.oidcLogin("someone")
	p.expect(p.do("GET", "/api/auth/me", nil, nil, s), 200, "")
	p.expect(p.do("PATCH", "/api/providers/keycloak", m{"enabled": false}, nil, p.admin), 200, "")
	p.expect(p.do("GET", "/api/auth/me", nil, nil, s), 401, "")
	if s, loc := p.oidcLogin("someone"); s != "" || loc != "/login?error=disabled" {
		t.Fatalf("login at a disabled provider: %q %s", s, loc)
	}
}

func TestWaitingAccountsAreBounded(t *testing.T) {
	p := newProvWorld(t)
	// ten new accounts per client, the eleventh is refused (a flood of logins at the provider would fill the user list)
	for i := 0; i < providerNewMax; i++ {
		if s, _ := p.oidcLogin(fmt.Sprintf("flood-%d", i)); s == "" {
			t.Fatalf("login %d refused", i)
		}
	}
	if s, loc := p.oidcLogin("flood-extra"); s != "" || loc != "/login?error=throttled" {
		t.Fatalf("eleventh new account: %q %s", s, loc)
	}
	// an existing account can still come back
	if s, _ := p.oidcLogin("flood-0"); s == "" {
		t.Fatal("a known account was refused")
	}
	// the total of waiting accounts is bounded too
	p2 := newProvWorld(t)
	for i := 0; i < maxWaitingAccounts; i++ {
		if _, _, err := p2.au.ProviderUser("keycloak", fmt.Sprintf("pre-%d", i), ""); err != nil {
			t.Fatal(err)
		}
	}
	if s, loc := p2.oidcLogin("one-too-many"); s != "" || loc != "/login?error=capacity" {
		t.Fatalf("beyond the cap: %q %s", s, loc)
	}
	// someone who is bound to a group is not waiting and gets in
	p2.oidc.Groups["bound"] = []string{"mods"}
	p2.expect(p2.groupBinding("group:keycloak:mods", rbac.RoleViewer, m{"kind": "all"}), 201, "")
	if s, _ := p2.oidcLogin("bound"); s == "" {
		t.Fatal("a bound person was held out by the waiting cap")
	}
}

func TestCheckAccessCountsGroupGrants(t *testing.T) {
	p := newProvWorld(t)
	p.oidc.Groups["g"] = []string{"mods"}
	p.expect(p.groupBinding("group:keycloak:mods", rbac.RoleModerator, m{"kind": "tags", "tags": []string{"eu"}}), 201, "")
	p.oidcLogin("g")
	var id string
	for _, u := range jmList(t, p.expect(p.do("GET", "/api/users", nil, nil, p.admin), 200, "")) {
		if u["provider"] == "keycloak" {
			id = u["id"].(string)
			if len(u["groups"].([]any)) != 1 {
				t.Fatalf("groups on the user: %v", u)
			}
		}
	}
	r := p.expect(p.do("GET", "/api/access/check?user="+id+"&server="+p.eu1+"&permission=players.kick", nil, nil, p.admin), 200, "")
	if !strings.Contains(string(r.Body), `"allowed":true`) {
		t.Fatalf("%s", r.Body)
	}
	r = p.expect(p.do("GET", "/api/access/check?user="+id+"&server="+p.us1+"&permission=players.kick", nil, nil, p.admin), 200, "")
	if !strings.Contains(string(r.Body), `"allowed":false`) {
		t.Fatalf("%s", r.Body)
	}
}

func TestDefinitiveRefusalEndsTheSessionOfAPersonWithOnlyADirectBinding(t *testing.T) {
	p := newProvWorld(t)
	p.oidc.Groups["solo"] = []string{}
	s, _ := p.oidcLogin("solo")
	id := ""
	for _, u := range jmList(t, p.expect(p.do("GET", "/api/users", nil, nil, p.admin), 200, "")) {
		if u["provider"] == "keycloak" {
			id = u["id"].(string)
		}
	}
	p.expect(p.do("POST", "/api/users/"+id+"/bindings", m{"roleId": rbac.RoleViewer, "scope": m{"kind": "all"}}, nil, p.admin), 201, "")
	s, _ = p.oidcLogin("solo")
	p.expect(p.do("GET", "/api/auth/me", nil, nil, s), 200, "")
	p.oidc.RefreshFail, p.oidc.RefreshError = 400, "invalid_grant"
	p.advance(61 * time.Minute)
	p.idp.Sweep(context.Background())
	p.expect(p.do("GET", "/api/auth/me", nil, nil, s), 401, "")
}

func TestLoginStartedOnAnotherHostMovesToThePublicAddress(t *testing.T) {
	p := newProvWorld(t)
	r := p.do("GET", "/api/auth/start?provider=keycloak", nil, map[string]string{"Host": "localhost:1"}, "")
	if r.Code != 302 || r.H.Get("Location") != p.ts.URL+"/api/auth/start?provider=keycloak" {
		t.Fatalf("%d %s", r.Code, r.H.Get("Location"))
	}
	if cookieNamed(r, idp.CookieName) != "" {
		t.Fatal("a flow was started on the wrong host")
	}
}

// A re-login started on another host name keeps its purpose through the move to the public address, and the page it
// returns to is one of the local pages: an address of the request is never carried (no open redirect).
func TestReauthStartedOnAnotherHostCarriesReauthAndReturn(t *testing.T) {
	p := newProvWorld(t)
	for _, c := range []struct{ ret, want string }{
		{"/tokens", "/tokens"},
		{"https://evil.example/x", "/account/security"},
		{"//evil.example", "/account/security"},
	} {
		r := p.do("GET", "/api/auth/start?provider=keycloak&reauth=1&return="+url.QueryEscape(c.ret), nil, map[string]string{"Host": "localhost:1"}, "")
		want := p.ts.URL + "/api/auth/start?provider=keycloak&reauth=1&return=" + url.QueryEscape(c.want)
		if r.Code != 302 || r.H.Get("Location") != want {
			t.Fatalf("%q: %d %s, want %s", c.ret, r.Code, r.H.Get("Location"), want)
		}
	}
}

// The group form is built from this answer: every configured provider, with the
// Discord server id the form shows read-only, and nothing secret.
func TestGroupBindingsListProvidersForTheForm(t *testing.T) {
	p := newProvWorld(t)
	r := p.do("GET", "/api/group-bindings", nil, nil, p.admin)
	p.expect(r, 200, "")
	for _, secret := range []string{"clientSecret", "clientId", p.disc.Secret, p.disc.ClientID} {
		if strings.Contains(string(r.Body), secret) {
			t.Errorf("answer carries %q: %s", secret, r.Body)
		}
	}
	var out struct {
		Providers []struct{ ID, Kind, Name, GuildID string } `json:"providers"`
	}
	if err := json.Unmarshal(r.Body, &out); err != nil {
		t.Fatal(err)
	}
	byID := map[string]string{}
	for _, x := range out.Providers {
		byID[x.ID] = x.Kind + "/" + x.GuildID
	}
	if byID["keycloak"] != "oidc/" || byID["discord"] != "discord/"+p.disc.GuildID || len(byID) != 2 {
		t.Errorf("providers: %v", byID)
	}
	// a Discord role is accepted by its id only, and only in the configured server
	g := p.disc.GuildID
	p.expect(p.groupBinding("discord:"+g+":Moderators", rbac.RoleViewer, m{"kind": "all"}), 400, "bad_request")
	p.expect(p.groupBinding("discord:700000000000009:900000000000001", rbac.RoleViewer, m{"kind": "all"}), 400, "bad_request")
	p.expect(p.groupBinding("discord:"+g+":900000000000002", rbac.RoleViewer, m{"kind": "all"}), 201, "")
}
