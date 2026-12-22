// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"bytes"
	"encoding/json"
	"log"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/audit"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
)

func bearer(secret string) map[string]string {
	return map[string]string{"Authorization": "Bearer " + secret, "X-Panel": ""}
}

type madeToken struct {
	Secret string
	ID     string
}

// mkToken creates a token as the session and returns the secret and id (the status must be 201).
func (e *testEnv) mkToken(cookie, name string, bindings ...map[string]any) madeToken {
	e.t.Helper()
	r := e.do("POST", "/api/tokens", map[string]any{"name": name, "bindings": bindings}, nil, cookie)
	if r.Code != 201 {
		e.t.Fatalf("create token %s: %d %s", name, r.Code, r.Body)
	}
	var out struct {
		Token string
		Info  struct{ ID string }
	}
	json.Unmarshal(r.Body, &out)
	return madeToken{out.Token, out.Info.ID}
}

func bind(role string, sc rbac.Scope) map[string]any {
	return map[string]any{"roleId": role, "scope": sc}
}

func TestTokenBearerBasics(t *testing.T) {
	var logs bytes.Buffer
	log.SetOutput(&logs)
	defer log.SetOutput(os.Stderr)
	w := newWorld(t)
	tk := w.mkToken(w.admin, "ci", bind(rbac.RoleModerator, rbac.AllScope))
	if !strings.HasPrefix(tk.Secret, "rct_") || len(tk.Secret) < 40 {
		t.Fatalf("secret %q", tk.Secret)
	}
	// no X-Panel header, no cookie
	if r := w.do("GET", "/api/servers", nil, bearer(tk.Secret), ""); r.Code != 200 || !strings.Contains(string(r.Body), w.eu1) {
		t.Fatalf("list: %d %s", r.Code, r.Body)
	}
	if r := w.do("POST", "/api/servers/"+w.eu1+"/actions", map[string]any{"action": "kick", "playerId": "5"}, bearer(tk.Secret), ""); r.Code != 200 && r.Code != 204 {
		t.Errorf("a write by token without X-Panel: %d %s", r.Code, r.Body)
	}
	if r := w.do("POST", "/api/servers/"+w.eu1+"/runtime", map[string]any{"action": "restart"}, bearer(tk.Secret), ""); r.Code != 403 {
		t.Errorf("beyond the token's role: %d %s", r.Code, r.Body)
	}
	// the cookie alone keeps its CSRF rule
	if r := w.do("POST", "/api/servers/"+w.eu1+"/actions", map[string]any{"action": "kick", "playerId": "5"}, map[string]string{"X-Panel": ""}, w.admin); r.Code != 403 {
		t.Errorf("a cookie write without X-Panel: %d", r.Code)
	}
	// a bad or foreign credential never falls back to the cookie
	for _, h := range []string{"Bearer rct_nope", "Bearer ", "Bearer " + strings.TrimPrefix(tk.Secret, "rct_")} {
		if r := w.do("GET", "/api/servers", nil, map[string]string{"Authorization": h}, w.admin); r.Code != 401 {
			t.Errorf("Authorization %q with a valid cookie: %d", h, r.Code)
		}
	}
	// another scheme (HTTP Basic from a reverse proxy) is not ours: the cookie decides (review of PR #54, minor 9)
	for _, h := range []string{"Basic abc", "Token " + tk.Secret} {
		if r := w.do("GET", "/api/servers", nil, map[string]string{"Authorization": h}, w.admin); r.Code != 200 {
			t.Errorf("Authorization %q with a valid cookie: %d", h, r.Code)
		}
	}
	// me tells it is a token
	me := jsonOf(w.do("GET", "/api/auth/me", nil, bearer(tk.Secret), "").Body)
	if me["token"] != true || !strings.HasPrefix(me["user"].(string), "token:ci") {
		t.Errorf("me: %v", me)
	}
	// audit: the actor is the token's name and its owner
	found := false
	for _, e := range one(w.audit.List(auditFilter("player.action"))) {
		if strings.HasPrefix(e.Actor, "token:ci (admin)") && e.ActorID == "token:"+tk.ID {
			found = true
		}
	}
	if !found {
		t.Error("the action by token is not attributed to the token and its owner")
	}
	// the secret is stored as a hash only and never logged
	var n int
	w.st.DB.QueryRow(`SELECT COUNT(*) FROM api_tokens WHERE token_hash=? OR token_hash LIKE '%'||?||'%'`, tk.Secret, tk.Secret[4:20]).Scan(&n)
	if n != 0 || strings.Contains(logs.String(), tk.Secret[4:]) {
		t.Errorf("the token secret is stored or logged (rows %d)", n)
	}
	for _, a := range one(w.audit.List(auditFilter(""))) {
		if strings.Contains(a.Target+a.Detail+a.Actor, tk.Secret[4:]) {
			t.Fatal("the token secret is in the audit log")
		}
	}
	// listed without the secret, with last use
	r := w.do("GET", "/api/tokens", nil, nil, w.admin)
	if strings.Contains(string(r.Body), tk.Secret[4:]) || !strings.Contains(string(r.Body), `"lastUsedAt":"`) {
		t.Errorf("token list: %s", r.Body)
	}
}

func TestTokenCannotReachAdminRoutes(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	// roles that carry what no token may have are refused when binding
	for _, role := range []string{rbac.RoleSuperAdmin, w.mustRole("accounts", rbac.UsersManage), w.mustRole("rbac", rbac.RBACManage), w.mustRole("authm", rbac.AuthManage)} {
		if r := w.do("POST", "/api/tokens", map[string]any{"name": "x", "bindings": []any{bind(role, rbac.AllScope)}}, nil, w.admin); r.Code != 409 || errCode(r.Body) != "token_role" {
			t.Errorf("role %s for a token: %d %s", role, r.Code, r.Body)
		}
	}
	// even a binding made behind the API's back gives nothing of the three (defence in depth)
	tk := w.mkToken(w.admin, "all", bind(rbac.RoleAdmin, rbac.AllScope))
	rl, _ := w.rbac.CreateRole(nil, "sneaky", []rbac.Perm{rbac.ServersView, rbac.UsersManage, rbac.RBACManage, rbac.AuthManage})
	w.rbac.AddBinding(rl.ID, rbac.TokenSubject(tk.ID), rbac.AllScope)
	w.rbac.AddBinding(rbac.RoleSuperAdmin, rbac.TokenSubject(tk.ID), rbac.AllScope)
	n := 0
	for _, d := range w.srv.Routes() {
		if d.Public {
			continue
		}
		method, p, _ := strings.Cut(d.Pattern, " ")
		p = strings.NewReplacer("{id}", w.eu1, "{playerId}", "5", "{cmd}", "help").Replace(p)
		if strings.HasPrefix(p, "/api/bans/") {
			p = "/api/bans/1"
		}
		var body any
		if method != "GET" {
			body = map[string]any{}
		}
		if d.Pattern == "GET /api/events" || strings.HasSuffix(p, "/stream") || strings.HasSuffix(p, "/log") {
			continue // streams: the permission is the one of every other route
		}
		r := w.do(method, p, body, bearer(tk.Secret), "")
		switch {
		case d.Session && d.Pattern != "GET /api/auth/me":
			n++
			if r.Code != 403 || !strings.Contains(string(r.Body), "token") {
				t.Errorf("%s with a token: %d %s", d.Pattern, r.Code, r.Body)
			}
		case d.Perm == rbac.UsersManage || d.Perm == rbac.RBACManage || d.Perm == rbac.AuthManage:
			n++
			if r.Code != 403 {
				t.Errorf("%s (%s) with a token: %d %s", d.Pattern, d.Perm, r.Code, r.Body)
			}
		}
	}
	if n < 40 {
		t.Fatalf("only %d admin and session routes swept", n)
	}
	// and a token cannot make tokens or change a password
	if r := w.do("POST", "/api/tokens", map[string]any{"name": "child", "bindings": []any{bind(rbac.RoleViewer, rbac.AllScope)}}, bearer(tk.Secret), ""); r.Code != 403 {
		t.Errorf("a token made a token: %d", r.Code)
	}
}

func TestTokenGrantCeilingAndDirectAuthority(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	// the moderator (tag eu) may not hand out more than it holds
	if r := w.do("POST", "/api/tokens", map[string]any{"name": "x", "bindings": []any{bind(rbac.RoleAdmin, rbac.AllScope)}}, nil, w.mod); r.Code != 403 {
		t.Errorf("Admin on all for a moderator's token: %d %s", r.Code, r.Body)
	}
	if r := w.do("POST", "/api/tokens", map[string]any{"name": "x", "bindings": []any{bind(rbac.RoleModerator, tagScope("us"))}}, nil, w.mod); r.Code != 403 {
		t.Errorf("another tag: %d %s", r.Code, r.Body)
	}
	w.mkToken(w.mod, "own", bind(rbac.RoleViewer, tagScope("eu")))
	// ida is Admin on eu1 only
	if r := w.do("POST", "/api/tokens", map[string]any{"name": "x", "bindings": []any{bind(rbac.RoleModerator, rbac.Scope{Kind: rbac.ScopeServers, Servers: []string{w.us1}})}}, nil, w.ia); r.Code != 403 {
		t.Errorf("a server outside the creator's scope: %d %s", r.Code, r.Body)
	}
	// nothing made on a refusal: the failed requests left no token
	if toks := jsonList(w.do("GET", "/api/tokens", nil, nil, w.ia).Body); len(toks) != 0 {
		t.Errorf("tokens after refusals: %v", toks)
	}
	// service tokens need rbac.manage; ordinary users never see them
	if r := w.do("POST", "/api/tokens", map[string]any{"name": "svc", "service": true, "bindings": []any{bind(rbac.RoleViewer, tagScope("eu"))}}, nil, w.mod); r.Code != 403 {
		t.Errorf("a service token by a moderator: %d", r.Code)
	}
	svc := w.mkToken(w.admin, "svc", bind(rbac.RoleViewer, rbac.AllScope))
	_ = svc
	var seen int
	for _, tk := range jsonList(w.do("GET", "/api/tokens", nil, nil, w.admin).Body) {
		if tk["service"] == true {
			seen++
		}
	}
	for _, tk := range jsonList(w.do("GET", "/api/tokens", nil, nil, w.mod).Body) {
		if tk["service"] == true {
			t.Error("a moderator sees a service token")
		}
	}
	// lifetime: default 90 days, at most one year
	r := w.do("POST", "/api/tokens", map[string]any{"name": "y", "expiresInDays": 366, "bindings": []any{bind(rbac.RoleViewer, rbac.AllScope)}}, nil, w.admin)
	if r.Code != 400 {
		t.Errorf("366 days: %d", r.Code)
	}
	r = w.do("POST", "/api/tokens", map[string]any{"name": "y", "expiresInDays": 365, "bindings": []any{bind(rbac.RoleViewer, rbac.AllScope)}}, nil, w.admin)
	if r.Code != 201 {
		t.Errorf("365 days: %d %s", r.Code, r.Body)
	}
	r = w.do("POST", "/api/tokens", map[string]any{"name": "def", "bindings": []any{bind(rbac.RoleViewer, rbac.AllScope)}}, nil, w.admin)
	var out struct{ Info struct{ ExpiresAt time.Time } }
	json.Unmarshal(r.Body, &out)
	if d := time.Until(out.Info.ExpiresAt); d < 89*24*time.Hour || d > 91*24*time.Hour {
		t.Errorf("default lifetime %v", d)
	}
}

func jsonList(b []byte) []map[string]any {
	var m []map[string]any
	json.Unmarshal(b, &m)
	return m
}

func TestTokenAuthorityIsLimitedByTheOwnerNow(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	tk := w.mkToken(w.mod, "mine", bind(rbac.RoleModerator, tagScope("eu")))
	if r := w.do("GET", "/api/servers", nil, bearer(tk.Secret), ""); r.Code != 200 || !strings.Contains(string(r.Body), w.eu1) {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	// the owner is demoted to a viewer of us1: the token keeps the old grants on paper but may do no more than the owner
	for _, b := range w.rbac.BindingsOf(rbac.UserSubject(w.userID("mod"))) {
		w.rbac.RemoveBinding(b.ID)
	}
	w.rbac.AddBinding(rbac.RoleViewer, rbac.UserSubject(w.userID("mod")), rbac.Scope{Kind: rbac.ScopeServers, Servers: []string{w.us1}})
	r := w.do("GET", "/api/servers", nil, bearer(tk.Secret), "")
	if strings.Contains(string(r.Body), w.eu1) || strings.Contains(string(r.Body), w.eu2) {
		t.Errorf("a demoted owner's token still sees eu: %s", r.Body)
	}
	if r := w.do("POST", "/api/servers/"+w.eu1+"/actions", map[string]any{"action": "kick", "playerId": "5"}, bearer(tk.Secret), ""); r.Code == 200 || r.Code == 204 {
		t.Errorf("a demoted owner's token kicked: %d", r.Code)
	}
}

func TestTokenRevokedExpiredAndOwnerDisabled(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	a := w.mkToken(w.admin, "a", bind(rbac.RoleViewer, rbac.AllScope))
	b := w.mkToken(w.admin, "b", bind(rbac.RoleViewer, rbac.AllScope))
	c := w.mkToken(w.mod, "c", bind(rbac.RoleViewer, tagScope("eu")))
	for _, s := range []string{a.Secret, b.Secret, c.Secret} {
		if r := w.do("GET", "/api/servers", nil, bearer(s), ""); r.Code != 200 {
			t.Fatalf("%d", r.Code)
		}
	}
	// revoked: refused at once, its bindings gone
	if r := w.do("DELETE", "/api/tokens/"+a.ID, nil, nil, w.admin); r.Code != 204 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	if r := w.do("GET", "/api/servers", nil, bearer(a.Secret), ""); r.Code != 401 {
		t.Errorf("a revoked token: %d", r.Code)
	}
	if len(w.rbac.BindingsOf(rbac.TokenSubject(a.ID))) != 0 {
		t.Error("the bindings of a revoked token stay")
	}
	// someone else's token is not confirmed
	if r := w.do("DELETE", "/api/tokens/"+c.ID, nil, nil, w.viewer); r.Code != 404 {
		t.Errorf("revoking another's token: %d", r.Code)
	}
	// expired
	w.st.DB.Exec(`UPDATE api_tokens SET expires_at=? WHERE id=?`, time.Now().Add(-time.Minute).UTC().Format(time.RFC3339), b.ID)
	if r := w.do("GET", "/api/servers", nil, bearer(b.Secret), ""); r.Code != 401 {
		t.Errorf("an expired token: %d", r.Code)
	}
	// owner disabled: refused, and the token does not come back when the owner is enabled
	if r := w.do("PATCH", "/api/users/"+w.userID("mod"), map[string]any{"disabled": true}, nil, w.admin); r.Code != 200 {
		t.Fatalf("disable: %d %s", r.Code, r.Body)
	}
	if r := w.do("GET", "/api/servers", nil, bearer(c.Secret), ""); r.Code != 401 {
		t.Errorf("a token of a disabled owner: %d", r.Code)
	}
	w.do("PATCH", "/api/users/"+w.userID("mod"), map[string]any{"disabled": false}, nil, w.admin)
	if r := w.do("GET", "/api/servers", nil, bearer(c.Secret), ""); r.Code != 401 {
		t.Errorf("the token came back with its owner: %d", r.Code)
	}
	if w.auditCount("token.create") < 3 || w.auditCount("token.revoke") < 2 {
		t.Error("token changes are not all audited")
	}
}

func TestTokenStreamsEnd(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	tk := w.mkToken(w.admin, "sse", bind(rbac.RoleViewer, rbac.AllScope))
	c := openSSE(t, w.testEnv, "/api/events", "", map[string]string{"Authorization": "Bearer " + tk.Secret})
	if !c.waitFor("event", 5*time.Second) {
		t.Fatal("no event over SSE with a token")
	}
	// a change of the token's own bindings ends the stream
	for _, b := range w.rbac.BindingsOf(rbac.TokenSubject(tk.ID)) {
		w.rbac.RemoveBinding(b.ID)
	}
	if !c.ended(5 * time.Second) {
		t.Error("the stream outlived a change of the token's bindings")
	}
	// revoking ends it too
	tk2 := w.mkToken(w.admin, "sse2", bind(rbac.RoleViewer, rbac.AllScope))
	c2 := openSSE(t, w.testEnv, "/api/events", "", map[string]string{"Authorization": "Bearer " + tk2.Secret})
	if !c2.waitFor("event", 5*time.Second) {
		t.Fatal("no event")
	}
	w.do("DELETE", "/api/tokens/"+tk2.ID, nil, nil, w.admin)
	if !c2.ended(5 * time.Second) {
		t.Error("the stream outlived the revoked token")
	}
	// and the owner's demotion ends the streams of the owner's tokens
	tk3 := w.mkToken(w.mod, "sse3", bind(rbac.RoleViewer, tagScope("eu")))
	c3 := openSSE(t, w.testEnv, "/api/events", "", map[string]string{"Authorization": "Bearer " + tk3.Secret})
	if !c3.waitFor("event", 5*time.Second) {
		t.Fatal("no event")
	}
	for _, b := range w.rbac.BindingsOf(rbac.UserSubject(w.userID("mod"))) {
		w.rbac.RemoveBinding(b.ID)
	}
	if !c3.ended(5 * time.Second) {
		t.Error("the stream outlived the demotion of the token's owner")
	}
}

func auditFilter(action string) audit.Filter { return audit.Filter{Action: action, Limit: 200} }
