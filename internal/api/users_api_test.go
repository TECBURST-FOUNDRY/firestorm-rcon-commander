// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/audit"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
)

type m = map[string]any

func jm(t *testing.T, r resp) m {
	t.Helper()
	var out m
	if err := json.Unmarshal(r.Body, &out); err != nil {
		t.Fatalf("not an object (%d): %s", r.Code, r.Body)
	}
	return out
}

func (e *testEnv) expect(r resp, code int, errc string) resp {
	e.t.Helper()
	if r.Code != code || (errc != "" && errCode(r.Body) != errc) {
		e.t.Fatalf("want %d %s, got %d %s", code, errc, r.Code, r.Body)
	}
	return r
}

// invite creates a user through the API and returns its id and invite token.
func (e *testEnv) invite(cookie, name string, bindings ...m) (id, token string) {
	e.t.Helper()
	r := e.expect(e.do("POST", "/api/users", m{"username": name, "displayName": strings.ToUpper(name), "bindings": bindings}, nil, cookie), 201, "")
	o := jm(e.t, r)
	return o["user"].(m)["id"].(string), o["invite"].(m)["token"].(string)
}

func (e *testEnv) accept(token, pw string) (cookie string, r resp) {
	r = e.do("POST", "/api/invite/accept", m{"token": token, "password": pw}, nil, "")
	for _, c := range r.H.Values("Set-Cookie") {
		if strings.HasPrefix(c, CookieName+"=") {
			cookie = strings.TrimPrefix(strings.SplitN(c, ";", 2)[0], CookieName+"=")
		}
	}
	return
}

func (e *testEnv) auditRows(action string) []audit.Entry {
	rows, _, _ := e.audit.Search(audit.Query{Action: action, Limit: 200})
	return rows
}

func modBinding(tags ...string) m {
	return m{"roleId": rbac.RoleModerator, "scope": m{"kind": "tags", "tags": tags}}
}

func TestInviteFlowEndToEnd(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	id, tok := w.invite(w.admin, "newmod", modBinding("eu"))
	if len(tok) != 43 {
		t.Fatalf("token: %q", tok)
	}
	// the list shows it as invited with the role summary; the token is nowhere
	r := w.expect(w.do("GET", "/api/users", nil, nil, w.admin), 200, "")
	if strings.Contains(string(r.Body), tok) {
		t.Fatal("token in the user list")
	}
	var list []m
	json.Unmarshal(r.Body, &list)
	var row m
	for _, u := range list {
		if u["id"] == id {
			row = u
		}
	}
	if row == nil || row["status"] != "invited" || row["displayName"] != "NEWMOD" || row["pendingInvite"] == nil {
		t.Fatalf("row: %v", row)
	}
	bs := row["bindings"].([]any)
	if len(bs) != 1 || bs[0].(m)["roleName"] != "Moderator" || bs[0].(m)["appliesTo"].(float64) != 2 {
		t.Fatalf("bindings: %v", bs)
	}
	// the invitee (no session) opens the link
	l := w.expect(w.do("POST", "/api/invite/lookup", m{"token": tok}, nil, ""), 200, "")
	if o := jm(t, l); o["username"] != "newmod" || o["displayName"] != "NEWMOD" {
		t.Fatalf("lookup: %v", o)
	}
	if r := w.do("POST", "/api/invite/accept", m{"token": tok, "password": "short"}, nil, ""); r.Code != 400 || errCode(r.Body) != "bad_request" || !strings.Contains(string(r.Body), `"field":"password"`) {
		t.Fatalf("weak: %d %s", r.Code, r.Body)
	}
	cookie, ar := w.accept(tok, "a-brand-new-password")
	w.expect(ar, 204, "")
	if cookie == "" || !strings.Contains(strings.Join(ar.H.Values("Set-Cookie"), ";"), "HttpOnly") {
		t.Fatal("accepting logs the invitee in")
	}
	me := jm(t, w.expect(w.do("GET", "/api/auth/me", nil, nil, cookie), 200, ""))
	if me["user"] != "newmod" || len(me["servers"].(m)) != 2 {
		t.Fatalf("me: %v", me)
	}
	w.expect(w.do("GET", "/api/users", nil, nil, cookie), 403, "forbidden")
	// single use; same answer as an unknown token
	a := w.do("POST", "/api/invite/accept", m{"token": tok, "password": "another-password-1"}, nil, "")
	b := w.do("POST", "/api/invite/accept", m{"token": strings.Repeat("A", 43), "password": "another-password-1"}, nil, "")
	if a.Code != 404 || errCode(a.Body) != "invite_invalid" || a.Code != b.Code || string(a.Body) != string(b.Body) {
		t.Fatalf("replay %d %s vs unknown %d %s", a.Code, a.Body, b.Code, b.Body)
	}
	w.loginAs("newmod", "a-brand-new-password")
	for _, act := range []string{audit.UserCreate, audit.InviteCreate, audit.BindingAdd, audit.InviteAccept} {
		rows := w.auditRows(act)
		if len(rows) != 1 || (act != audit.InviteAccept && rows[0].Actor != "admin") || (act == audit.InviteAccept && rows[0].Actor != "newmod") {
			t.Errorf("audit %s: %+v", act, rows)
		}
		for _, x := range rows {
			if strings.Contains(x.Detail+x.Target, tok) {
				t.Errorf("token in audit row %+v", x)
			}
		}
	}
}

func TestInviteFailuresAreIdenticalAndThrottled(t *testing.T) {
	t.Parallel()
	e := setup(t)
	admin := e.login()
	id, tok := e.invite(admin, "user1")
	e.expect(e.do("DELETE", "/api/users/"+id+"/invite", nil, nil, admin), 204, "")
	_, tok2 := e.invite(admin, "user2")
	uid2 := func() string {
		var list []m
		json.Unmarshal(e.do("GET", "/api/users", nil, nil, admin).Body, &list)
		for _, u := range list {
			if u["username"] == "user2" {
				return u["id"].(string)
			}
		}
		return ""
	}()
	e.expect(e.do("PATCH", "/api/users/"+uid2, m{"disabled": true}, nil, admin), 200, "")
	var bodies []string
	for _, c := range []string{tok, tok2, "", "x", strings.Repeat("-", 43)} {
		for _, path := range []string{"/api/invite/lookup", "/api/invite/accept"} {
			r := e.do("POST", path, m{"token": c, "password": "a-brand-new-password"}, nil, "")
			if r.Code != 404 || errCode(r.Body) != "invite_invalid" {
				t.Fatalf("%s %q: %d %s", path, c, r.Code, r.Body)
			}
			bodies = append(bodies, string(r.Body))
		}
	}
	for _, b := range bodies {
		if b != bodies[0] {
			t.Fatalf("different answers: %s vs %s", b, bodies[0])
		}
	}
	// the token is not accepted in the URL or the query
	e.expect(e.do("POST", "/api/invite/lookup?token="+tok2, m{}, nil, ""), 404, "invite_invalid")
	// 10 failures were counted; the limit is 20 per client and window
	got429 := false
	for i := 0; i < 30 && !got429; i++ {
		got429 = e.do("POST", "/api/invite/lookup", m{"token": fmt.Sprintf("%043d", i)}, nil, "").Code == 429
	}
	if !got429 {
		t.Fatal("token guessing is not throttled")
	}
}

func TestCreateUserWithBindingsNeedsRBACManage(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	um := w.custom("usermgr", "Users only", []rbac.Perm{rbac.UsersManage})
	w.expect(w.do("POST", "/api/users", m{"username": "xx1", "bindings": []m{modBinding("eu")}}, nil, um), 403, "forbidden")
	if _, tok := w.invite(um, "xx2"); tok == "" {
		t.Fatal("users.manage alone may invite without bindings")
	}
	w.expect(w.do("GET", "/api/users", nil, nil, um), 200, "")
	w.expect(w.do("GET", "/api/roles", nil, nil, um), 403, "forbidden")
	// duplicates (case-insensitive), bad names, unknown role, super admin with a tag scope: nothing is created
	w.expect(w.do("POST", "/api/users", m{"username": "XX2"}, nil, w.admin), 409, "user_taken")
	w.expect(w.do("POST", "/api/users", m{"username": "has space"}, nil, w.admin), 400, "bad_request")
	w.expect(w.do("POST", "/api/users", m{"username": "yy1", "bindings": []m{{"roleId": "nope", "scope": m{"kind": "all"}}}}, nil, w.admin), 400, "bad_request")
	w.expect(w.do("POST", "/api/users", m{"username": "yy2", "bindings": []m{{"roleId": rbac.RoleSuperAdmin, "scope": m{"kind": "tags", "tags": []string{"eu"}}}}}, nil, w.admin), 400, "bad_request")
	w.expect(w.do("POST", "/api/users", m{"username": "yy3", "bindings": []m{{"roleId": rbac.RoleViewer, "scope": m{"kind": "servers", "servers": []string{"nope"}}}}}, nil, w.admin), 400, "invalid_server")
	var list []m
	json.Unmarshal(w.do("GET", "/api/users", nil, nil, w.admin).Body, &list)
	for _, u := range list {
		if strings.HasPrefix(u["username"].(string), "y") {
			t.Fatalf("a refused request left a user behind: %v", u)
		}
	}
}

// custom makes a user with a custom role (all servers) and returns its cookie.
func (w *world) custom(name, role string, perms []rbac.Perm) string {
	w.t.Helper()
	rl, err := w.rbac.CreateRole(nil, role, perms)
	if err != nil {
		w.t.Fatal(err)
	}
	return w.newUser(name, rl.ID, rbac.AllScope)
}

func (w *world) userID(name string) string {
	var list []m
	json.Unmarshal(w.do("GET", "/api/users", nil, nil, w.admin).Body, &list)
	for _, u := range list {
		if u["username"] == name {
			return u["id"].(string)
		}
	}
	w.t.Fatalf("no user %s", name)
	return ""
}

func TestLockoutProtection(t *testing.T) {
	t.Parallel()
	e := setup(t)
	admin := e.login()
	var adminID string
	var list []m
	json.Unmarshal(e.do("GET", "/api/users", nil, nil, admin).Body, &list)
	adminID = list[0]["id"].(string)
	bid := int64(list[0]["bindings"].([]any)[0].(m)["id"].(float64))
	e.expect(e.do("PATCH", "/api/users/"+adminID, m{"disabled": true}, nil, admin), 409, "lockout")
	e.expect(e.do("DELETE", "/api/users/"+adminID, nil, nil, admin), 409, "lockout")
	e.expect(e.do("DELETE", fmt.Sprintf("/api/bindings/%d", bid), nil, nil, admin), 409, "lockout")
	// a second Super admin lifts the protection; disabling it ends its sessions
	id2, tok := e.invite(admin, "second", m{"roleId": rbac.RoleSuperAdmin, "scope": m{"kind": "all"}})
	c2, _ := e.accept(tok, "a-brand-new-password")
	e.expect(e.do("GET", "/api/auth/me", nil, nil, c2), 200, "")
	e.expect(e.do("PATCH", "/api/users/"+id2, m{"disabled": true}, nil, admin), 200, "")
	e.expect(e.do("GET", "/api/auth/me", nil, nil, c2), 401, "")
	// the disabled one does not count: the admin is the last again
	e.expect(e.do("PATCH", "/api/users/"+adminID, m{"disabled": true}, nil, admin), 409, "lockout")
	e.expect(e.do("PATCH", "/api/users/"+id2, m{"disabled": false}, nil, admin), 200, "")
	e.expect(e.do("DELETE", "/api/users/"+id2, nil, nil, admin), 204, "")
	e.expect(e.do("DELETE", "/api/users/"+id2, nil, nil, admin), 404, "not_found")
	for _, a := range []string{audit.UserDisable, audit.UserEnable, audit.UserDelete} {
		if rows := e.auditRows(a); len(rows) != 1 || rows[0].Actor != "admin" || rows[0].Target != "second" {
			t.Errorf("audit %s: %+v", a, rows)
		}
	}
}

func TestParallelDisablesLeaveASuperAdmin(t *testing.T) {
	t.Parallel()
	e := setup(t)
	admin := e.login()
	id2, tok := e.invite(admin, "second", m{"roleId": rbac.RoleSuperAdmin, "scope": m{"kind": "all"}})
	c2, _ := e.accept(tok, "a-brand-new-password")
	var list []m
	json.Unmarshal(e.do("GET", "/api/users", nil, nil, admin).Body, &list)
	var ids []string
	for _, u := range list {
		ids = append(ids, u["id"].(string))
	}
	res := make(chan int, 2)
	go func() { res <- e.do("PATCH", "/api/users/"+ids[0], m{"disabled": true}, nil, c2).Code }()
	go func() { res <- e.do("PATCH", "/api/users/"+id2, m{"disabled": true}, nil, admin).Code }()
	a, b := <-res, <-res
	if (a == 200) == (b == 200) {
		t.Fatalf("exactly one disable may succeed, got %d and %d", a, b)
	}
}

func TestAccountManagersCannotTakeOverStrongerAccounts(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	mgr := w.custom("mgr", "Account manager", []rbac.Perm{rbac.UsersManage, rbac.RBACManage})
	rootID := w.userID("admin")
	for _, c := range []struct {
		method, path string
		body         any
	}{
		{"POST", "/api/users/" + rootID + "/invite", nil},
		{"PATCH", "/api/users/" + rootID, m{"disabled": true}},
		{"PATCH", "/api/users/" + rootID, m{"displayName": "pwned"}},
		{"DELETE", "/api/users/" + rootID, nil},
		{"POST", "/api/users/" + w.userID("mod") + "/invite", nil},
	} {
		if r := w.do(c.method, c.path, c.body, nil, mgr); r.Code != 403 {
			t.Errorf("%s %s: %d %s", c.method, c.path, r.Code, r.Body)
		}
	}
	// and cannot hand itself more
	w.expect(w.do("POST", "/api/users/"+w.userID("mgr")+"/bindings", m{"roleId": rbac.RoleSuperAdmin, "scope": m{"kind": "all"}}, nil, mgr), 403, "forbidden")
	w.expect(w.do("POST", "/api/users/"+w.userID("mgr")+"/bindings", m{"roleId": rbac.RoleAdmin, "scope": m{"kind": "all"}}, nil, mgr), 403, "forbidden")
	// but it manages an account without permissions
	id, _ := w.invite(mgr, "plain")
	w.expect(w.do("PATCH", "/api/users/"+id, m{"displayName": "Plain Jane"}, nil, mgr), 200, "")
}

func TestReinviteIsAPasswordReset(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	id := w.userID("viewer")
	old := w.viewer
	r := w.expect(w.do("POST", "/api/users/"+id+"/invite", nil, nil, w.admin), 201, "")
	tok := jm(t, r)["token"].(string)
	w.expect(w.do("GET", "/api/auth/me", nil, nil, old), 200, "") // the link alone changes nothing
	w.loginAs("viewer", "a-long-enough-pass")
	nc, ar := w.accept(tok, "a-different-password")
	w.expect(ar, 204, "")
	w.expect(w.do("GET", "/api/auth/me", nil, nil, old), 401, "")
	w.expect(w.do("GET", "/api/auth/me", nil, nil, nc), 200, "")
	if r := w.do("POST", "/api/auth/login", m{"username": "viewer", "password": "a-long-enough-pass"}, nil, ""); r.Code != 401 {
		t.Fatalf("old password: %d", r.Code)
	}
	// a disabled user gets no link
	w.expect(w.do("PATCH", "/api/users/"+id, m{"disabled": true}, nil, w.admin), 200, "")
	w.expect(w.do("POST", "/api/users/"+id+"/invite", nil, nil, w.admin), 409, "user_disabled")
}

func TestBindingsAPI(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	id := w.userID("viewer")
	// a binding to a server that does not exist is refused; to a server it is stored, with its live status
	w.expect(w.do("POST", "/api/users/"+id+"/bindings", m{"roleId": rbac.RoleViewer, "scope": m{"kind": "servers", "servers": []string{"nope"}}}, nil, w.admin), 400, "invalid_server")
	w.expect(w.do("POST", "/api/users/nope/bindings", m{"roleId": rbac.RoleViewer, "scope": m{"kind": "all"}}, nil, w.admin), 404, "not_found")
	r := w.expect(w.do("POST", "/api/users/"+id+"/bindings", m{"roleId": rbac.RoleModerator, "scope": m{"kind": "servers", "servers": []string{w.eu1, w.us1, w.eu1}}}, nil, w.admin), 201, "")
	b := jm(t, r)
	if b["appliesTo"].(float64) != 2 || b["inert"] != false || b["roleName"] != "Moderator" {
		t.Fatalf("binding: %v", b)
	}
	old := w.viewer
	w.expect(w.do("GET", "/api/auth/me", nil, nil, old), 401, "") // the binding ended its sessions
	w.viewer = w.loginAs("viewer", "a-long-enough-pass")
	// a tag nobody carries is stored and shown as inert
	r = w.expect(w.do("POST", "/api/users/"+id+"/bindings", m{"roleId": rbac.RoleViewer, "scope": m{"kind": "tags", "tags": []string{"ghost"}}}, nil, w.admin), 201, "")
	g := jm(t, r)
	if g["inert"] != true || fmt.Sprint(g["unknown"]) != "[ghost]" {
		t.Fatalf("inert binding: %v", g)
	}
	// deleting a server leaves its binding behind as inert
	w.expect(w.do("DELETE", "/api/servers/"+w.us1, nil, nil, w.admin), 204, "")
	d := jm(t, w.expect(w.do("GET", "/api/users/"+id, nil, nil, w.admin), 200, ""))
	for _, x := range d["bindings"].([]any) {
		bb := x.(m)
		if bb["id"] == b["id"] && (bb["appliesTo"].(float64) != 1 || fmt.Sprint(bb["unknown"]) != "["+w.us1+"]") {
			t.Fatalf("after deleting us1: %v", bb)
		}
	}
	w.expect(w.do("DELETE", fmt.Sprintf("/api/bindings/%d", int64(g["id"].(float64))), nil, nil, w.admin), 204, "")
	w.expect(w.do("DELETE", fmt.Sprintf("/api/bindings/%d", int64(g["id"].(float64))), nil, nil, w.admin), 404, "not_found")
	if len(w.auditRows(audit.BindingAdd)) < 2 || len(w.auditRows(audit.BindingRemove)) != 1 {
		t.Fatalf("audit: add %d remove %d", len(w.auditRows(audit.BindingAdd)), len(w.auditRows(audit.BindingRemove)))
	}
}

func TestRolesAPI(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	r := jm(t, w.expect(w.do("GET", "/api/roles", nil, nil, w.admin), 200, ""))
	roles := r["roles"].([]any)
	if len(roles) != 4 || roles[0].(m)["id"] != "viewer" || roles[3].(m)["id"] != "super_admin" || roles[3].(m)["editable"] != false {
		t.Fatalf("templates: %v", roles)
	}
	cat := r["catalogue"].([]any)
	if len(cat) != len(rbac.Catalogue)-1 || cat[0].(m)["group"] == "" {
		t.Fatalf("catalogue: %v", cat)
	}
	c := jm(t, w.expect(w.do("POST", "/api/roles", m{"name": "Night mod", "permissions": []string{"servers.view", "players.kick"}}, nil, w.admin), 201, ""))
	id := c["id"].(string)
	w.expect(w.do("POST", "/api/roles", m{"name": "night MOD", "permissions": []string{"servers.view"}}, nil, w.admin), 409, "role_name_taken")
	w.expect(w.do("POST", "/api/roles", m{"name": "C", "permissions": []string{"console.run"}}, nil, w.admin), 400, "bad_request")
	w.expect(w.do("POST", "/api/roles", m{"name": "C", "permissions": []string{"zzz"}}, nil, w.admin), 400, "bad_request")
	w.expect(w.do("PATCH", "/api/roles/viewer", m{"name": "x"}, nil, w.admin), 400, "role_builtin")
	w.expect(w.do("PATCH", "/api/roles/super_admin", m{"permissions": []string{"servers.view"}}, nil, w.admin), 400, "role_builtin")
	w.expect(w.do("DELETE", "/api/roles/admin", nil, nil, w.admin), 400, "role_builtin")
	w.expect(w.do("PATCH", "/api/roles/"+id, m{"name": "Day mod", "permissions": []string{"servers.view", "log.view"}}, nil, w.admin), 200, "")
	// bound: delete refused, the list names the binding
	bid := jm(t, w.expect(w.do("POST", "/api/users/"+w.userID("viewer")+"/bindings", m{"roleId": id, "scope": m{"kind": "all"}}, nil, w.admin), 201, ""))["id"]
	d := w.expect(w.do("DELETE", "/api/roles/"+id, nil, nil, w.admin), 409, "role_in_use")
	if !strings.Contains(string(d.Body), `"count":"1"`) {
		t.Fatalf("count: %s", d.Body)
	}
	list := jm(t, w.do("GET", "/api/roles", nil, nil, w.admin))["roles"].([]any)
	var found bool
	for _, x := range list {
		if x.(m)["id"] == id {
			bs := x.(m)["bindings"].([]any)
			found = len(bs) == 1 && bs[0].(m)["username"] == "viewer" && bs[0].(m)["id"] == bid
		}
	}
	if !found {
		t.Fatalf("bindings of the role not listed: %v", list)
	}
	w.expect(w.do("DELETE", fmt.Sprintf("/api/bindings/%d", int64(bid.(float64))), nil, nil, w.admin), 204, "")
	w.expect(w.do("DELETE", "/api/roles/"+id, nil, nil, w.admin), 204, "")
	w.expect(w.do("DELETE", "/api/roles/"+id, nil, nil, w.admin), 404, "not_found")
	for _, a := range []string{audit.RoleCreate, audit.RoleUpdate, audit.RoleDelete} {
		if rows := w.auditRows(a); len(rows) != 1 || rows[0].Actor != "admin" {
			t.Errorf("audit %s: %+v", a, rows)
		}
	}
	// a role editor cannot put in what it does not hold
	mgr := w.custom("mgr", "Role editor", []rbac.Perm{rbac.RBACManage})
	w.expect(w.do("POST", "/api/roles", m{"name": "Sneaky", "permissions": []string{"server.runtime"}}, nil, mgr), 403, "forbidden")
	w.expect(w.do("POST", "/api/roles", m{"name": "Fine", "permissions": []string{"rbac.manage"}}, nil, mgr), 201, "")
}

func TestRoleEditEndsSessionsOfBoundUsers(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	rl, _ := w.rbac.CreateRole(nil, "R", []rbac.Perm{rbac.ServersView})
	c := w.newUser("bound", rl.ID, rbac.AllScope)
	w.expect(w.do("GET", "/api/auth/me", nil, nil, c), 200, "")
	w.expect(w.do("PATCH", "/api/roles/"+rl.ID, m{"permissions": []string{"servers.view", "log.view"}}, nil, w.admin), 200, "")
	w.expect(w.do("GET", "/api/auth/me", nil, nil, c), 401, "")
}

func TestCheckAccess(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	id := w.userID("mod")
	r := jm(t, w.expect(w.do("GET", "/api/access/check?user="+id+"&server="+w.eu1+"&permission=players.kick", nil, nil, w.admin), 200, ""))
	c := r["checks"].([]any)
	if len(c) != 1 || c[0].(m)["allowed"] != true {
		t.Fatalf("kick on eu1: %v", r)
	}
	via := c[0].(m)["via"].([]any)[0].(m)
	if via["roleId"] != "moderator" || via["roleName"] != "Moderator" || via["scope"].(m)["kind"] != "tags" {
		t.Fatalf("via: %v", via)
	}
	c = jm(t, w.do("GET", "/api/access/check?user="+id+"&server="+w.us1+"&permission=players.kick", nil, nil, w.admin))["checks"].([]any)
	if c[0].(m)["allowed"] != false || c[0].(m)["reason"] != "outside_scope" {
		t.Fatalf("kick on us1: %v", c)
	}
	// the matrix: every permission once
	all := jm(t, w.do("GET", "/api/access/check?user="+id+"&server="+w.eu1, nil, nil, w.admin))["checks"].([]any)
	if len(all) != len(rbac.Catalogue) {
		t.Fatalf("matrix has %d rows", len(all))
	}
	w.expect(w.do("GET", "/api/access/check?user="+id+"&permission=players.kick", nil, nil, w.admin), 400, "bad_request")
	w.expect(w.do("GET", "/api/access/check?user="+id+"&server=nope&permission=players.kick", nil, nil, w.admin), 404, "not_found")
	w.expect(w.do("GET", "/api/access/check?user=nope&server="+w.eu1, nil, nil, w.admin), 404, "not_found")
	w.expect(w.do("GET", "/api/access/check?user="+id+"&server="+w.eu1+"&permission=bogus", nil, nil, w.admin), 400, "bad_request")
	g := jm(t, w.do("GET", "/api/access/check?user="+id+"&permission=users.manage", nil, nil, w.admin))["checks"].([]any)
	if g[0].(m)["allowed"] != false || g[0].(m)["global"] != true {
		t.Fatalf("global: %v", g)
	}
	w.expect(w.do("GET", "/api/access/check?user="+id+"&server="+w.eu1, nil, nil, w.mod), 403, "forbidden")
	// a disabled account has nothing
	w.expect(w.do("PATCH", "/api/users/"+id, m{"disabled": true}, nil, w.admin), 200, "")
	d := jm(t, w.do("GET", "/api/access/check?user="+id+"&server="+w.eu1+"&permission=players.kick", nil, nil, w.admin))["checks"].([]any)
	if d[0].(m)["allowed"] != false || d[0].(m)["reason"] != "disabled" {
		t.Fatalf("disabled: %v", d)
	}
	tg := jm(t, w.expect(w.do("GET", "/api/access/targets", nil, nil, w.admin), 200, ""))
	if len(tg["servers"].([]any)) != 3 || len(tg["tags"].([]any)) != 2 || len(tg["users"].([]any)) < 4 {
		t.Fatalf("targets: %v", tg)
	}
}

func TestAuditViewScopeAndRedaction(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.audit.Add(audit.Entry{Actor: "ann", ServerID: w.eu1, Action: audit.Console, Target: "ClientVarList 10.9.8.7", Detail: "hwid " + secretHWID})
	w.audit.Add(audit.Entry{Actor: "ann", ServerID: w.us1, Action: audit.PlayerAction, Target: "kick"})
	w.audit.Add(audit.Entry{Actor: "ann", Action: audit.RBACChange, Target: "global row"})
	w.audit.Add(audit.Entry{Actor: "ann", ServerID: "deleted-server", Action: audit.PlayerAction, Target: "gone"})
	rd := w.custom("auditor", "Audit all", []rbac.Perm{rbac.AuditView, rbac.ServersView})
	ra := w.newUser("eu-auditor", w.mustRole("EU auditor", rbac.AuditView, rbac.ServersView), tagScope("eu"))
	ri := w.newUser("eu-ident", w.mustRole("EU ident", rbac.AuditView, rbac.ServersView, rbac.PlayersViewIdentifiers), tagScope("eu"))
	rows := func(c, q string) []audit.Entry {
		r := w.expect(w.do("GET", "/api/audit"+q, nil, nil, c), 200, "")
		var out []audit.Entry
		json.Unmarshal(r.Body, &out)
		return out
	}
	// a scoped reader: its servers only, no global rows, no deleted servers; identifiers redacted
	got := rows(ra, "?actor=ann&limit=100")
	if len(got) != 1 || got[0].ServerID != w.eu1 {
		t.Fatalf("scoped rows: %+v", got)
	}
	if b := got[0].Target + got[0].Detail; strings.Contains(b, "10.9.8.7") || strings.Contains(b, secretHWID) {
		t.Fatalf("identifiers in the audit view of a reader without the permission: %q", b)
	}
	if got := rows(ri, "?actor=ann"); !strings.Contains(got[0].Target, "10.9.8.7") {
		t.Fatalf("a reader with the permission sees the value: %+v", got)
	}
	if n := len(w.auditRowsBy(audit.IdentifiersOpen, "eu-ident")); n != 1 {
		t.Fatalf("opening identifiers through the audit view is audited once: %d", n)
	}
	// a reader with audit.view on all servers sees global and deleted-server rows, still redacted without identifiers
	all := rows(rd, "?actor=ann")
	if len(all) != 4 {
		t.Fatalf("all-scope reader: %d rows", len(all))
	}
	for _, x := range all {
		if strings.Contains(x.Target+x.Detail, "10.9.8.7") || strings.Contains(x.Target+x.Detail, secretHWID) {
			t.Fatalf("leak to a reader without identifiers: %+v", x)
		}
	}
	// the admin sees the value; no audit.view at all is 403
	if g := rows(w.admin, "?actor=ann&server="+w.eu1); len(g) != 1 || !strings.Contains(g[0].Target, "10.9.8.7") {
		t.Fatalf("admin: %+v", g)
	}
	w.expect(w.do("GET", "/api/audit", nil, nil, w.mod), 403, "forbidden")
	// filters, pagination header
	r := w.expect(w.do("GET", "/api/audit?actor=ann&action=player.action&limit=1&offset=1", nil, nil, w.admin), 200, "")
	if r.H.Get("X-Total-Count") != "2" {
		t.Fatalf("total %q", r.H.Get("X-Total-Count"))
	}
	var one []audit.Entry
	json.Unmarshal(r.Body, &one)
	if len(one) != 1 {
		t.Fatalf("page: %d", len(one))
	}
	from := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	if r := w.expect(w.do("GET", "/api/audit?from="+from, nil, nil, w.admin), 200, ""); r.H.Get("X-Total-Count") != "0" {
		t.Fatalf("future range: %s", r.H.Get("X-Total-Count"))
	}
	w.expect(w.do("GET", "/api/audit?from=yesterday", nil, nil, w.admin), 400, "bad_request")
	// a server filter cannot widen a scoped reader's view
	if g := rows(ra, "?server="+w.us1); len(g) != 0 {
		t.Fatalf("server filter widened the scope: %+v", g)
	}
}

func (w *world) mustRole(name string, perms ...rbac.Perm) string {
	rl, err := w.rbac.CreateRole(nil, name, perms)
	if err != nil {
		w.t.Fatal(err)
	}
	return rl.ID
}

func (e *testEnv) auditRowsBy(action, actor string) []audit.Entry {
	rows, _, _ := e.audit.Search(audit.Query{Action: action, Actor: actor})
	return rows
}

// Every users.manage and rbac.manage route refuses an account that holds only the other one, and every route that
// reads or changes accounts answers an account that holds the right one with something other than 403.
func TestAdminRoutesAreSeparatedByPermission(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	onlyUsers := w.custom("onlyusers", "Only users", []rbac.Perm{rbac.UsersManage})
	onlyRBAC := w.custom("onlyrbac", "Only rbac", []rbac.Perm{rbac.RBACManage})
	n := 0
	for _, d := range w.srv.Routes() {
		if d.Perm != rbac.UsersManage && d.Perm != rbac.RBACManage {
			continue
		}
		n++
		method, p, _ := strings.Cut(d.Pattern, " ")
		p = strings.NewReplacer("{id}", "u_nobody").Replace(p)
		wrong, right := onlyRBAC, onlyUsers
		if d.Perm == rbac.RBACManage {
			wrong, right = onlyUsers, onlyRBAC
		}
		var body any
		if method != "GET" {
			body = m{}
		}
		if r := w.do(method, p, body, nil, wrong); r.Code != 403 {
			t.Errorf("%s with the other permission: %d %s", d.Pattern, r.Code, r.Body)
		}
		if r := w.do(method, p, body, nil, right); r.Code == 403 || r.Code == 401 {
			t.Errorf("%s with its permission: %d %s", d.Pattern, r.Code, r.Body)
		}
	}
	if n < 14 {
		t.Fatalf("only %d admin routes swept", n)
	}
}
