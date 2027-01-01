// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"bufio"
	"context"
	"encoding/json"
	"go/ast"
	"go/parser"
	gotoken "go/token"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/audit"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/bans"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/history"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/instance"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/privacy"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
)

const (
	secretIP   = "10.0.0.5"
	secretHWID = "c6d3cd1e1-3eb9-9471-fa82-69aa7638e1cc"
	secretUUID = "cfa71afe6-4379-b16ca-51ff-16c7c05dc5e"
)

var tagScope = func(tags ...string) rbac.Scope { return rbac.Scope{Kind: rbac.ScopeTags, Tags: tags} }

// newUser creates a local user bound to a role and returns its session cookie.
func (e *testEnv) newUser(name, role string, sc rbac.Scope) string {
	e.t.Helper()
	u, err := e.au.CreateUser(name, "", "a-long-enough-pass")
	if err != nil {
		e.t.Fatal(err)
	}
	if role != "" {
		if _, err := e.rbac.AddBinding(role, rbac.UserSubject(u.ID), sc); err != nil {
			e.t.Fatal(err)
		}
	}
	return e.loginAs(name, "a-long-enough-pass")
}

func (e *testEnv) loginAs(name, pw string) string {
	e.t.Helper()
	r := e.do("POST", "/api/auth/login", map[string]string{"username": name, "password": pw}, nil, "")
	if r.Code != 204 {
		e.t.Fatalf("login %s: %d %s", name, r.Code, r.Body)
	}
	for _, c := range r.H.Values("Set-Cookie") {
		if strings.HasPrefix(c, CookieName+"=") {
			return strings.TrimPrefix(strings.SplitN(c, ";", 2)[0], CookieName+"=")
		}
	}
	e.t.Fatal("no cookie")
	return ""
}

func (e *testEnv) addNamed(cookie, name string, tags []string) string {
	e.t.Helper()
	r := e.do("POST", "/api/servers", map[string]any{"name": name, "host": "127.0.0.1", "rconPort": e.rcon.Port(), "password": "pw", "runtime": "none", "tags": tags}, nil, cookie)
	if r.Code != 201 {
		e.t.Fatalf("add %s: %d %s", name, r.Code, r.Body)
	}
	var s instance.Summary
	json.Unmarshal(r.Body, &s)
	return s.ID
}

// sse reads a stream for d and returns what arrived.
func (e *testEnv) sse(path, cookie string, d time.Duration) (status int, body string) {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", e.ts.URL+path, nil)
	req.AddCookie(&http.Cookie{Name: CookieName, Value: cookie})
	r, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer r.Body.Close()
	var sb strings.Builder
	sc := bufio.NewScanner(r.Body)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		sb.WriteString(sc.Text() + "\n")
	}
	return r.StatusCode, sb.String()
}

// joinPlayer makes the game log a join with identifiers (all servers share the fake game).
func (e *testEnv) joinPlayer(name, id, ip, hwid, uuid string) {
	e.rcon.Emit("PLAYER", "Enter;", "GDI,"+id+","+name, "from", ip, "hwid", hwid, "UUID", uuid)
}

func (e *testEnv) waitFor(what string, ok func() bool) {
	e.t.Helper()
	for i := 0; i < 100; i++ {
		if ok() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	e.t.Fatalf("timeout: %s", what)
}

// world: servers eu1, eu2 (tag eu), us1 (tag us) and the player Anna with identifiers on all of them.
type world struct {
	*testEnv
	admin           string
	eu1, eu2, us1   string
	mod, viewer, ia string // moderator on tag eu, viewer on all, identifier-admin on eu1 only
}

func newWorld(t *testing.T) *world {
	e := setup(t)
	w := &world{testEnv: e, admin: e.login()}
	w.eu1 = e.addNamed(w.admin, "EU One", []string{"eu"})
	w.eu2 = e.addNamed(w.admin, "EU Two", []string{"eu"})
	w.us1 = e.addNamed(w.admin, "US One", []string{"us"})
	e.waitFor("servers online", func() bool {
		var l []instance.Summary
		json.Unmarshal(e.do("GET", "/api/servers", nil, nil, w.admin).Body, &l)
		n := 0
		for _, s := range l {
			if s.State == "online" {
				n++
			}
		}
		return n == 3
	})
	w.joinPlayer("Anna", "5", "10.0.0.5", secretHWID, secretUUID)
	e.waitFor("player on every server", func() bool {
		for _, id := range []string{w.eu1, w.eu2, w.us1} {
			r := e.do("GET", "/api/servers/"+id, nil, nil, w.admin)
			if !strings.Contains(string(r.Body), secretHWID) {
				return false
			}
		}
		return true
	})
	w.mod = e.newUser("mod", rbac.RoleModerator, tagScope("eu"))
	w.viewer = e.newUser("viewer", rbac.RoleViewer, rbac.AllScope)
	w.ia = e.newUser("ida", rbac.RoleAdmin, rbac.Scope{Kind: rbac.ScopeServers, Servers: []string{w.eu1}})
	return w
}

// ---- every route has a declaration ----

// funcKey names a function the way the scan below allows it: "route" and
// "routes" only as methods of *Server.
func funcKey(fn *ast.FuncDecl) string {
	if fn.Recv != nil && len(fn.Recv.List) == 1 {
		if st, ok := fn.Recv.List[0].Type.(*ast.StarExpr); ok {
			if id, ok := st.X.(*ast.Ident); ok {
				return id.Name + "." + fn.Name.Name
			}
		}
	}
	return fn.Name.Name
}

var registrationNames = map[string]bool{"Handle": true, "HandleFunc": true, "NewServeMux": true, "ServeMux": true}

func parseNonTest(t *testing.T, dir string) map[string]*ast.File {
	t.Helper()
	names, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]*ast.File{}
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		if files[name], err = parser.ParseFile(gotoken.NewFileSet(), name, nil, 0); err != nil {
			t.Fatal(err)
		}
	}
	if len(files) == 0 {
		t.Fatalf("no source files in %s", dir)
	}
	return files
}

// A route can only come from Server.route (declaration with permission and scope source). The scan fails on
//   - any reference to .mux outside newServer, (*Server).route and (*Server).routes (an alias, a method value,
//     the mux handed to a helper);
//   - any Handle, HandleFunc, NewServeMux or ServeMux outside them, in internal/api and in cmd/rcon-commander;
//   - a registration in routes() other than the /api/ catch-all, and in cmd/ any handler but api.New.
func TestEveryRouteIsDeclared(t *testing.T) {
	t.Parallel()
	allowedMux := map[string]bool{"newServer": true, "Server.route": true, "Server.routes": true, "Server.ServeHTTP": true} // ServeHTTP: only s.mux.ServeHTTP, see TestNothingServesOutsideTheDeclaredRoutes
	for name, f := range parseNonTest(t, ".") {
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok {
				// package-level variables and types may not reach for the mux or register either (the field of Server may name its type)
				if gd, isGen := d.(*ast.GenDecl); isGen && gd.Tok == gotoken.TYPE && gd.Specs[0].(*ast.TypeSpec).Name.Name == "Server" {
					continue
				}
				ast.Inspect(d, func(n ast.Node) bool {
					if sel, ok := n.(*ast.SelectorExpr); ok && (sel.Sel.Name == "mux" || registrationNames[sel.Sel.Name]) {
						t.Errorf("%s: %s outside a function", name, sel.Sel.Name)
					}
					return true
				})
				continue
			}
			key := funcKey(fn)
			// registrations that are allowed: HandleFunc in route(), HandleFunc("/api/", ...) in routes()
			okSel := map[*ast.SelectorExpr]bool{}
			ast.Inspect(fn, func(n ast.Node) bool {
				c, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := c.Fun.(*ast.SelectorExpr)
				if !ok || sel.Sel.Name != "HandleFunc" {
					return true
				}
				if key == "Server.route" {
					okSel[sel] = true
				}
				if key == "Server.routes" {
					if lit, ok := c.Args[0].(*ast.BasicLit); ok && lit.Value == `"/api/"` {
						okSel[sel] = true
					}
				}
				return true
			})
			ast.Inspect(fn, func(n ast.Node) bool {
				sel, ok := n.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				if sel.Sel.Name == "mux" && !allowedMux[key] {
					t.Errorf("%s: %s references the mux (only newServer, route, routes and ServeHTTP may)", name, key)
				}
				if registrationNames[sel.Sel.Name] && !okSel[sel] && !(key == "newServer" && sel.Sel.Name == "NewServeMux") {
					t.Errorf("%s: %s registers a handler or builds a mux outside Server.route: %s", name, key, sel.Sel.Name)
				}
				return true
			})
		}
	}
	// cmd/: no routes of its own; the server's handler is api.New(...)
	for name, f := range parseNonTest(t, "../../cmd/rcon-commander") {
		ast.Inspect(f, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.SelectorExpr:
				if registrationNames[x.Sel.Name] {
					t.Errorf("%s: %s: cmd must not register handlers or build a mux", name, x.Sel.Name)
				}
			case *ast.CompositeLit:
				if sel, ok := x.Type.(*ast.SelectorExpr); ok && sel.Sel.Name == "Server" {
					for _, el := range x.Elts {
						kv, ok := el.(*ast.KeyValueExpr)
						if !ok || kv.Key.(*ast.Ident).Name != "Handler" {
							continue
						}
						c, ok := kv.Value.(*ast.CallExpr)
						fun, isSel := ast.Expr(nil), false
						if ok {
							fun = c.Fun
							_, isSel = fun.(*ast.SelectorExpr)
						}
						if !ok || !isSel || fun.(*ast.SelectorExpr).Sel.Name != "New" || fun.(*ast.SelectorExpr).X.(*ast.Ident).Name != "api" {
							t.Errorf("%s: the http.Server handler must be api.New(...)", name)
						}
					}
				}
			}
			return true
		})
	}
}

// The routes that need no permission are exactly these; adding one is a decision of its own.
func TestRouteTablePublicAndSessionRoutesAreExact(t *testing.T) {
	t.Parallel()
	e := setup(t)
	var pub, sess []string
	for _, d := range e.srv.Routes() {
		switch {
		case d.Public:
			pub = append(pub, d.Pattern)
		case d.Session:
			sess = append(sess, d.Pattern)
		}
	}
	sort.Strings(pub)
	sort.Strings(sess)
	if got, want := strings.Join(pub, ", "), "GET /api/auth/callback/{provider}, GET /api/auth/providers, GET /api/auth/start, GET /api/health, GET /api/setup, POST /api/auth/2fa, POST /api/auth/2fa/passkey/begin, POST /api/auth/2fa/passkey/finish, POST /api/auth/login, POST /api/auth/passkey/begin, POST /api/auth/passkey/finish, POST /api/invite/accept, POST /api/invite/lookup, POST /api/setup"; got != want {
		t.Errorf("public routes: %s", got)
	}
	if got, want := strings.Join(sess, ", "), "DELETE /api/account/passkeys/{id}, DELETE /api/account/sessions, DELETE /api/account/sessions/{id}, DELETE /api/account/totp, DELETE /api/tokens/{id}, GET /api/account/security, GET /api/account/sessions, GET /api/auth/me, GET /api/tokens, GET /api/tokens/options, PATCH /api/account/passkeys/{id}, POST /api/account/passkeys/begin, POST /api/account/passkeys/finish, POST /api/account/reauth, POST /api/account/reauth/passkey/begin, POST /api/account/reauth/passkey/finish, POST /api/account/recovery-codes, POST /api/account/totp, POST /api/account/totp/confirm, POST /api/auth/logout, POST /api/auth/password, POST /api/tokens, PUT /api/account/passkey-login"; got != want {
		t.Errorf("session-only routes: %s", got)
	}
	// public is keyed by method and path: the same path with another method needs a session
	if r := e.do("GET", "/api/auth/login", nil, nil, ""); r.Code != 401 {
		t.Errorf("GET on the path of the public login: %d", r.Code)
	}
	if r := e.do("POST", "/api/health", map[string]any{}, nil, ""); r.Code != 401 {
		t.Errorf("POST on the path of the public health check: %d", r.Code)
	}
	if r := e.do("HEAD", "/api/health", nil, nil, ""); r.Code != 200 {
		t.Errorf("HEAD follows GET: %d", r.Code)
	}
}

// Every write route refuses a Viewer on all servers (it holds servers.view, log.view, history.view, bans.view): a route
// declared with too weak a permission, or a handler that forgot its own check, shows here.
func TestRouteTableViewerCannotWrite(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.do("POST", "/api/bans", map[string]any{"name": "x", "hwid": "h-1-2-3", "reason": "r"}, nil, w.admin)
	bodies := map[string]any{
		"POST /api/servers/{id}/actions":                map[string]any{"action": "kick", "playerId": "5"},
		"POST /api/servers/{id}/runtime":                map[string]any{"action": "restart"},
		"POST /api/servers/{id}/console":                map[string]any{"command": "ServerInfo"},
		"PATCH /api/servers/{id}":                       map[string]any{"name": "Renamed by a viewer"},
		"POST /api/servers":                             map[string]any{"name": "N", "host": "127.0.0.1", "rconPort": 1, "password": "p"},
		"POST /api/bans":                                map[string]any{"hwid": "h-9-9-9", "reason": "r"},
		"POST /api/servers/{id}/players/{playerId}/ban": map[string]any{"reason": "r"},
	}
	n := 0
	for _, d := range w.srv.Routes() {
		method, p, _ := strings.Cut(d.Pattern, " ")
		if method == "GET" || d.Public || d.Session {
			continue
		}
		n++
		p = strings.NewReplacer("{id}", w.eu1, "{playerId}", "5", "{cmd}", "help").Replace(p)
		if strings.HasPrefix(p, "/api/bans/") {
			p = "/api/bans/1"
		}
		body, ok := bodies[d.Pattern]
		if !ok {
			body = map[string]any{}
		}
		if r := w.do(method, p, body, nil, w.viewer); r.Code != 403 {
			t.Errorf("%s as a viewer on all servers: %d %s", d.Pattern, r.Code, r.Body)
		}
	}
	if n < 9 {
		t.Fatalf("only %d write routes swept", n)
	}
	// nothing changed
	var l []instance.Summary
	json.Unmarshal(w.do("GET", "/api/servers", nil, nil, w.admin).Body, &l)
	if len(l) != 3 {
		t.Fatalf("servers: %d", len(l))
	}
}

// The same sweep over the read routes (review 2, m8). The Viewer role reads exactly the routes below: a new GET (an audit log
// declared servers.view, say) answers a viewer 403 until someone decides it belongs here. A viewer of us1 only gets 404 for
// what lies on eu1 and nothing of eu1 from the lists.
var viewerReads = map[string]bool{
	"GET /api/bans": true, "GET /api/events": true, "GET /api/history": true, "GET /api/history/shared": true, "GET /api/servers": true, "GET /api/servers/{id}": true,
	"GET /api/servers/{id}/history": true, "GET /api/servers/{id}/names": true, "GET /api/servers/{id}/log": true, "GET /api/servers/{id}/stream": true,
}

// nonServerID are the routes whose {id} is not a server (a user, a role, a binding).
var nonServerID = map[string]bool{"GET /api/users/{id}": true}

func TestRouteTableViewerSweepCoversReads(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.do("POST", "/api/bans", map[string]any{"sessionId": w.sessionID(w.admin, w.eu1), "identifiers": []string{"hwid"}, "reason": "r", "reach": "server", "serverId": w.eu1}, nil, w.admin)
	v := w.newUser("viewus", rbac.RoleViewer, rbac.Scope{Kind: rbac.ScopeServers, Servers: []string{w.us1}})
	leak := func(d routeDecl, r resp) {
		if b := string(r.Body); strings.Contains(b, w.eu1) || strings.Contains(b, "EU One") || strings.Contains(b, secretHWID) || strings.Contains(b, secretIP) {
			t.Errorf("%s leaks eu1: %s", d.Pattern, b)
		}
	}
	n := 0
	for _, d := range w.srv.Routes() {
		method, p, _ := strings.Cut(d.Pattern, " ")
		if method != "GET" || d.Public || d.Session {
			continue
		}
		n++
		stream := strings.HasSuffix(p, "/log") || strings.HasSuffix(p, "/stream") || p == "/api/events"
		if nonServerID[d.Pattern] { // {id} is a user, role or binding: the permission is global, a viewer is refused first
			if r := w.do("GET", strings.Replace(p, "{id}", "u_x", 1), nil, nil, v); r.Code != 403 {
				t.Errorf("%s as a viewer: %d %s", d.Pattern, r.Code, r.Body)
			}
			continue
		}
		if strings.Contains(p, "{id}") {
			fill := strings.NewReplacer("{cmd}", "help")
			if r := w.do("GET", fill.Replace(strings.Replace(p, "{id}", w.eu1, 1)), nil, nil, v); r.Code != 404 {
				t.Errorf("%s on an invisible server: %d %s", d.Pattern, r.Code, r.Body)
			}
			if stream { // open streams never end; the 404 above is the refusal that matters
				continue
			}
			r := w.do("GET", fill.Replace(strings.Replace(p, "{id}", w.us1, 1)), nil, nil, v)
			switch {
			case viewerReads[d.Pattern] && r.Code != 200:
				t.Errorf("%s on its own server: %d %s", d.Pattern, r.Code, r.Body)
			case !viewerReads[d.Pattern] && r.Code != 403:
				t.Errorf("%s is not a viewer read, got %d %s", d.Pattern, r.Code, r.Body)
			}
			continue
		}
		if p == "/api/events" { // a stream: the server filter is the part that can refuse at once
			if r := w.do("GET", p+"?server="+w.eu1, nil, nil, v); r.Code != 404 {
				t.Errorf("%s?server= an invisible server: %d %s", d.Pattern, r.Code, r.Body)
			}
			continue
		}
		r := w.do("GET", p, nil, nil, v)
		switch {
		case !viewerReads[d.Pattern]:
			if r.Code != 403 {
				t.Errorf("%s is not a viewer read, got %d %s", d.Pattern, r.Code, r.Body)
			}
		case r.Code != 200:
			t.Errorf("%s: %d %s", d.Pattern, r.Code, r.Body)
		default:
			leak(d, r)
		}
	}
	if n < 11 {
		t.Fatalf("only %d read routes swept", n)
	}
}

// Outside /api there is only the static UI: no route, no method but GET/HEAD, no spelling that reaches the mux.
func TestRouteTableOutsideAPIServesOnlyTheUI(t *testing.T) {
	t.Parallel()
	e := setup(t)
	c := e.login()
	for _, cookie := range []string{"", c} {
		for _, p := range []string{"/", "/index.html", "/servers/eu-one", "/API/servers", "/api", "//api/servers", "/apix/servers", "/assets/a.js"} {
			r := e.do("GET", p, nil, nil, cookie)
			if r.Code != 200 && r.Code != 404 && r.Code != 301 {
				t.Errorf("GET %s: %d", p, r.Code)
			}
			if strings.Contains(r.H.Get("Content-Type"), "json") || strings.Contains(string(r.Body), `"error"`) || strings.Contains(string(r.Body), "eu-one") {
				t.Errorf("GET %s answers like the API: %s", p, r.Body)
			}
		}
		for _, m := range []string{"POST", "PUT", "PATCH", "DELETE"} {
			for _, p := range []string{"/", "/servers", "/API/servers", "/index.html"} {
				if r := e.do(m, p, map[string]any{}, nil, cookie); r.Code != 405 {
					t.Errorf("%s %s: %d", m, p, r.Code)
				}
			}
		}
	}
}

func TestRouteTableAndSweepAsUserWithoutBindings(t *testing.T) {
	t.Parallel()
	e := setup(t)
	admin := e.login()
	id := e.addServer(admin)
	nobody := e.newUser("nobody", "", rbac.Scope{})
	e.do("POST", "/api/bans", map[string]any{"name": "x", "hwid": "h", "reason": "r"}, nil, admin)
	decls := e.srv.Routes()
	if len(decls) < 25 {
		t.Fatalf("only %d routes", len(decls))
	}
	var lines []string
	for _, d := range decls {
		lines = append(lines, d.Pattern+"\t"+string(d.Perm)+"\t"+string(d.Scope)+"\t"+d.Note)
		method, p, _ := strings.Cut(d.Pattern, " ")
		p = strings.NewReplacer("{id}", id, "{playerId}", "5", "{cmd}", "help").Replace(p)
		if strings.HasPrefix(p, "/api/bans/") {
			p = "/api/bans/1"
		}
		var body any
		if method != "GET" {
			body = map[string]any{}
		}
		if d.Pattern == "POST /api/auth/logout" { // would end the sweep's own session
			continue
		}
		r := e.do(method, p, body, nil, nobody)
		switch {
		case d.Public:
		case d.Session:
			// a session route answers its own errors (a wrong code, an unknown id); it must not refuse the session
			if c := errCode(r.Body); c == "unauthorized" || c == "forbidden" || c == "two_factor_required" {
				t.Errorf("%s: session route refused a logged-in user: %d %s", d.Pattern, r.Code, r.Body)
			}
		default:
			if r.Code != 403 && r.Code != 404 {
				t.Errorf("%s (%s): a user without bindings got %d %s", d.Pattern, d.Perm, r.Code, r.Body)
			}
		}
		if rb := e.do(method, p, body, nil, ""); !d.Public && rb.Code != 401 {
			t.Errorf("%s: without a session got %d", d.Pattern, rb.Code)
		}
	}
	if out := os.Getenv("ROUTES_OUT"); out != "" {
		sort.Strings(lines)
		os.WriteFile(out, []byte("pattern\tpermission\tscope source\tchecked in the handler\n"+strings.Join(lines, "\n")+"\n"), 0o644)
	}
	// the sweep must not have changed anything
	if r := e.do("GET", "/api/servers", nil, nil, admin); !strings.Contains(string(r.Body), id) {
		t.Fatal("server gone")
	}
}

// ---- scoped access ----

func TestModeratorSeesOnlyItsTag(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	var list []instance.Summary
	r := w.do("GET", "/api/servers", nil, nil, w.mod)
	json.Unmarshal(r.Body, &list)
	if len(list) != 2 {
		t.Fatalf("moderator sees %d servers: %s", len(list), r.Body)
	}
	for _, s := range list {
		if s.ID == w.us1 {
			t.Fatal("us1 leaked into the list")
		}
	}
	for _, p := range []string{"", "/log", "/history", "/stream"} {
		if r := w.do("GET", "/api/servers/"+w.us1+p, nil, nil, w.mod); r.Code != 404 {
			t.Errorf("GET us1%s: %d", p, r.Code)
		}
	}
	if r := w.do("GET", "/api/servers/"+w.eu1, nil, nil, w.mod); r.Code != 200 {
		t.Fatalf("eu1: %d", r.Code)
	}
	if r := w.do("POST", "/api/servers/"+w.us1+"/actions", map[string]any{"action": "kick", "playerId": "5"}, nil, w.mod); r.Code != 404 {
		t.Fatalf("kick on a server outside scope: %d", r.Code)
	}
	if r := w.do("POST", "/api/servers/"+w.eu1+"/actions", map[string]any{"action": "say", "text": "hi"}, nil, w.mod); r.Code != 200 {
		t.Fatalf("moderator says: %d %s", r.Code, r.Body)
	}
	for _, c := range []struct {
		m, p string
		b    any
	}{
		{"POST", "/api/servers/" + w.eu1 + "/actions", map[string]any{"action": "changemap", "text": "CNC-Field"}},                   // map.manage
		{"POST", "/api/servers/" + w.eu1 + "/actions", map[string]any{"action": "kill", "playerId": "5"}},                            // players.manage
		{"POST", "/api/servers/" + w.eu1 + "/actions", map[string]any{"action": "makeadmin", "playerId": "5", "playerName": "Anna"}}, // console.run
		{"POST", "/api/servers/" + w.eu1 + "/console", map[string]any{"command": "ServerInfo"}},
		{"GET", "/api/servers/" + w.eu1 + "/commands", nil},
		{"POST", "/api/servers/" + w.eu1 + "/runtime", map[string]any{"action": "restart"}},
		{"POST", "/api/servers/" + w.eu1 + "/runtime", map[string]any{"action": "update_when_empty"}},
		{"PATCH", "/api/servers/" + w.eu1, map[string]any{"name": "Renamed"}},
		{"DELETE", "/api/servers/" + w.eu1, nil},
		{"POST", "/api/servers", map[string]any{"name": "N", "host": "h", "rconPort": 1, "password": "p"}},
		{"GET", "/api/updates", nil},
		{"POST", "/api/updates/check", nil},
	} {
		if r := w.do(c.m, c.p, c.b, nil, w.mod); r.Code != 403 {
			t.Errorf("moderator %s %s: %d %s", c.m, c.p, r.Code, r.Body)
		}
	}
}

func TestGlobalOnlyPermissionsNeverFromScopedBindings(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	// ia = Admin template on server eu1 only: it has every scopable permission there
	if r := w.do("PATCH", "/api/servers/"+w.eu1, map[string]any{"name": "EU One!"}, nil, w.ia); r.Code != 200 {
		t.Fatalf("settings on its own server: %d %s", r.Code, r.Body)
	}
	for name, body := range map[string]map[string]any{
		"tags":          {"tags": []string{"eu", "us"}},
		"updateCommand": {"updateCommand": "/bin/true"},
		"host":          {"host": "127.0.0.2", "password": "pw"},
		"password":      {"password": "new"},
		"runtime":       {"runtime": "systemd", "unit": "x.service"},
	} {
		if r := w.do("PATCH", "/api/servers/"+w.eu1, body, nil, w.ia); r.Code != 403 {
			t.Errorf("PATCH %s through a scoped binding: %d %s", name, r.Code, r.Body)
		}
	}
	if r := w.do("DELETE", "/api/servers/"+w.eu1, nil, nil, w.ia); r.Code != 403 {
		t.Errorf("delete: %d", r.Code)
	}
	if r := w.do("POST", "/api/servers", map[string]any{"name": "N", "host": "h", "rconPort": 1, "password": "p"}, nil, w.ia); r.Code != 403 {
		t.Errorf("create: %d", r.Code)
	}
	// a field behind a global permission needs it even when sent unchanged (I2: the answer must not depend on the value)
	if r := w.do("PATCH", "/api/servers/"+w.eu1, map[string]any{"name": "EU One!!", "host": "127.0.0.1", "rconPort": w.rcon.Port(), "tags": []string{"eu"}}, nil, w.ia); r.Code != 403 {
		t.Errorf("unchanged connection fields: %d %s", r.Code, r.Body)
	}
	// the other server of the tag is outside its scope
	if r := w.do("PATCH", "/api/servers/"+w.eu2, map[string]any{"name": "x"}, nil, w.ia); r.Code != 404 {
		t.Errorf("outside scope: %d", r.Code)
	}
	// a super admin may do all of it
	if r := w.do("PATCH", "/api/servers/"+w.eu1, map[string]any{"tags": []string{"eu", "x"}}, nil, w.admin); r.Code != 200 {
		t.Errorf("super admin tags: %d %s", r.Code, r.Body)
	}
}

func TestConsoleNeedsIdentifiersEvenWithConsolePermission(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.rbac.PutRole(rbac.Role{ID: "console", Name: "Console", Perms: []rbac.Perm{rbac.ServersView, rbac.ConsoleRun}})
	c := w.newUser("conly", "console", rbac.AllScope)
	if r := w.do("POST", "/api/servers/"+w.eu1+"/console", map[string]any{"command": "ServerInfo"}, nil, c); r.Code != 403 {
		t.Fatalf("console without identifiers: %d", r.Code)
	}
	if r := w.do("POST", "/api/servers/"+w.eu1+"/console", map[string]any{"command": "ServerInfo"}, nil, w.ia); r.Code != 200 {
		t.Fatalf("console with identifiers: %d %s", r.Code, r.Body)
	}
}

// ---- identifier redaction on every leak path ----

func noSecrets(t *testing.T, where, body string) {
	t.Helper()
	for _, s := range []string{secretIP, secretHWID, secretUUID, strings.ToLower(secretHWID)} {
		if strings.Contains(body, s) {
			t.Errorf("%s leaks %q:\n%s", where, s, body)
		}
	}
}

func TestIdentifiersNeverReachAPrincipalWithoutThePermission(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.rcon.Emit("PLAYER", "Exit;", "GDI,5,Anna", "from", secretIP)
	w.waitFor("exit", func() bool { _, n, _ := w.hist.Search(w.eu1, "", 5, 0); return n >= 1 })
	w.joinPlayer("Anna", "5", "10.0.0.5", secretHWID, secretUUID)
	w.rcon.Emit("PLAYER", "HWID;", "player", "GDI,5,Anna", "hwid", secretHWID, "UUID", secretUUID)
	w.rcon.Emit("CHAT", "Say;", "GDI,5,Anna", "said:", "hello")
	w.waitFor("player back", func() bool {
		return strings.Contains(string(w.do("GET", "/api/servers/"+w.eu1, nil, nil, w.admin).Body), secretHWID)
	})
	// the unprivileged principals: moderator (tag eu) and viewer (all servers)
	for name, c := range map[string]string{"moderator": w.mod, "viewer": w.viewer} {
		for _, p := range []string{"/api/servers", "/api/servers/" + w.eu1, "/api/servers/" + w.eu2,
			"/api/servers/" + w.eu1 + "/history", "/api/servers/" + w.eu1 + "/history?q=anna", "/api/history", "/api/history?q=anna", "/api/history/shared", "/api/history/shared?q=anna", "/api/servers/" + w.eu1 + "/names", "/api/bans"} {
			r := w.do("GET", p, nil, nil, c)
			if r.Code != 200 {
				t.Errorf("%s GET %s: %d", name, p, r.Code)
			}
			noSecrets(t, name+" "+p, string(r.Body))
		}
		for _, p := range []string{"/api/servers/" + w.eu1 + "/stream", "/api/events?server=" + w.eu1, "/api/servers/" + w.eu1 + "/log"} {
			_, body := w.sse(p, c, 700*time.Millisecond)
			noSecrets(t, name+" SSE "+p, body)
			if !strings.Contains(body, "Anna") {
				t.Errorf("%s SSE %s shows no player at all:\n%s", name, p, body)
			}
		}
	}
	// the old log endpoint: the join lines are there but redacted
	_, body := w.sse("/api/servers/"+w.eu1+"/log", w.mod, 700*time.Millisecond)
	if !strings.Contains(body, "Enter;") || !strings.Contains(body, "[ip]") || !strings.Contains(body, "[hwid]") {
		t.Errorf("redacted log should show key-less tags instead of values:\n%s", body)
	}
	// the principal with the permission sees the values everywhere
	for _, p := range []string{"/api/servers/" + w.eu1, "/api/servers/" + w.eu1 + "/history", "/api/history"} {
		if r := w.do("GET", p, nil, nil, w.ia); !strings.Contains(string(r.Body), secretHWID) && !strings.Contains(string(r.Body), secretIP) {
			t.Errorf("identifier admin sees no values in %s: %s", p, r.Body)
		}
	}
	_, adminLog := w.sse("/api/servers/"+w.eu1+"/log", w.ia, 700*time.Millisecond)
	if !strings.Contains(adminLog, secretIP) && !strings.Contains(adminLog, secretHWID) {
		t.Errorf("identifier admin must see raw log lines:\n%s", adminLog)
	}
	// ia may see identifiers on eu1 only: eu2 is not even visible, and the fleet history is redacted per server
	r := w.do("GET", "/api/history", nil, nil, w.ia)
	var rows []history.Session
	json.Unmarshal(r.Body, &rows)
	for _, row := range rows {
		if row.ServerID != w.eu1 {
			t.Errorf("history of a server outside the scope: %+v", row)
		}
	}
}

func TestKeysAreStableAndGroupAliases(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	var d struct {
		PlayerList []instance.Player `json:"playerList"`
	}
	r := w.do("GET", "/api/servers/"+w.eu1, nil, nil, w.mod)
	json.Unmarshal(r.Body, &d)
	if len(d.PlayerList) != 1 || d.PlayerList[0].HWID != "" || d.PlayerList[0].Keys == nil {
		t.Fatalf("player: %s", r.Body)
	}
	want := w.keys.Key(privacy.KindHWID, secretHWID)
	if d.PlayerList[0].Keys.HWID != want {
		t.Fatalf("hwid key %q want %q", d.PlayerList[0].Keys.HWID, want)
	}
	// the same person on another server: the same key
	r = w.do("GET", "/api/servers/"+w.eu2, nil, nil, w.mod)
	json.Unmarshal(r.Body, &d)
	if d.PlayerList[0].Keys.HWID != want {
		t.Fatal("keys differ across servers")
	}
	// history rows carry the same keys and a session id
	var rows []history.Session
	r = w.do("GET", "/api/servers/"+w.eu1+"/history", nil, nil, w.mod)
	json.Unmarshal(r.Body, &rows)
	if len(rows) == 0 || rows[0].ID == 0 || rows[0].Keys == nil || rows[0].Keys.HWID != want {
		t.Fatalf("history row: %s", r.Body)
	}
}

func TestSearchQueryCannotGuessIdentifiers(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	for _, q := range []string{"c6d3c", "10.0.0", secretUUID[:6], "10.0.0.5"} {
		for _, p := range []string{"/api/servers/" + w.eu1 + "/history?q=", "/api/history?q=", "/api/bans?q="} {
			r := w.do("GET", p+q, nil, nil, w.mod)
			var rows []json.RawMessage
			json.Unmarshal(r.Body, &rows)
			if len(rows) != 0 {
				t.Errorf("moderator %s%s matched identifiers: %s", p, q, r.Body)
			}
		}
	}
	r := w.do("GET", "/api/servers/"+w.eu1+"/history?q=c6d3c", nil, nil, w.ia)
	if !strings.Contains(string(r.Body), "Anna") {
		t.Fatalf("identifier admin must find by hwid prefix: %s", r.Body)
	}
	if r := w.do("GET", "/api/servers/"+w.eu1+"/history?q=anna", nil, nil, w.mod); !strings.Contains(string(r.Body), "Anna") {
		t.Fatalf("names still match: %s", r.Body)
	}
}

// ---- bans: reach and ban without identifiers ----

func (w *world) sessionID(c, server string) int64 {
	var rows []history.Session
	json.Unmarshal(w.do("GET", "/api/servers/"+server+"/history", nil, nil, c).Body, &rows)
	if len(rows) == 0 {
		w.t.Fatal("no session")
	}
	return rows[0].ID
}

func TestBanReach(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	sid := w.sessionID(w.mod, w.eu1)
	ban := func(c string, body map[string]any) resp {
		body["sessionId"], body["reason"], body["identifiers"] = sid, "spam", []string{"hwid"}
		return w.do("POST", "/api/bans", body, nil, c)
	}
	if r := ban(w.mod, map[string]any{"reach": "server", "serverId": w.eu1}); r.Code != 201 {
		t.Fatalf("server reach: %d %s", r.Code, r.Body)
	}
	if r := ban(w.mod, map[string]any{"reach": "tags", "tags": []string{"eu"}}); r.Code != 201 {
		t.Fatalf("tag reach inside scope: %d %s", r.Code, r.Body)
	}
	for name, b := range map[string]map[string]any{
		"all":                {"reach": "all"},
		"server outside":     {"reach": "server", "serverId": w.us1},
		"tag outside":        {"reach": "tags", "tags": []string{"us"}},
		"tag with no server": {"reach": "tags", "tags": []string{"nowhere"}},
		"unknown server":     {"reach": "server", "serverId": "nope"},
	} {
		if r := ban(w.mod, b); r.Code == 201 {
			t.Errorf("%s: moderator created a ban beyond its reach", name)
		}
	}
	// a tag that is also on a server outside the scope is out of reach
	w.do("PATCH", "/api/servers/"+w.us1, map[string]any{"tags": []string{"us", "eu"}}, nil, w.admin)
	w.waitFor("server tags", func() bool { return true })
	if r := ban(w.mod, map[string]any{"reach": "tags", "tags": []string{"eu"}}); r.Code != 401 && r.Code != 404 {
		// the tag change ended the moderator's sessions (it depends on tags), so it must log in again
		t.Fatalf("session must have ended after the tag change: %d", r.Code)
	}
	w.mod = w.loginAs("mod", "a-long-enough-pass")
	if r := ban(w.mod, map[string]any{"reach": "tags", "tags": []string{"eu"}}); r.Code != 201 {
		t.Fatalf("a server that gained the tag is now in scope, so the ban is allowed: %d %s", r.Code, r.Body)
	}
	w.do("PATCH", "/api/servers/"+w.us1, map[string]any{"tags": []string{"us"}}, nil, w.admin)
	w.mod = w.loginAs("mod", "a-long-enough-pass")
	// the admin bans all servers; the moderator can see it (it covers eu) but not lift it
	var all bans.Ban
	r := w.do("POST", "/api/bans", map[string]any{"name": "Cheat", "hwid": "zzz", "reason": "cheating"}, nil, w.admin)
	json.Unmarshal(r.Body, &all)
	if all.Reach != "all" || all.CreatedBy != "admin" {
		t.Fatalf("admin ban: %s", r.Body)
	}
	if r := w.do("DELETE", "/api/bans/"+itoa(all.ID), nil, nil, w.mod); r.Code != 403 {
		t.Fatalf("lifting a ban beyond the reach: %d", r.Code)
	}
	var list []banRow
	json.Unmarshal(w.do("GET", "/api/bans", nil, nil, w.mod).Body, &list)
	var mine banRow
	for _, b := range list {
		if b.Reach == "tags" {
			mine = b
		}
		if b.ID == all.ID && b.CanLift {
			t.Error("canLift must be false for a ban beyond the reach")
		}
		if b.HWID != "" || b.IP != "" {
			t.Errorf("ban row leaks identifiers: %+v", b)
		}
		if b.Known == nil || !b.Known.HWID { // the kinds a ban holds are known, values and keys are not sent (C1, C2)
			t.Errorf("ban row without the known kinds: %+v", b)
		}
	}
	if mine.ID == 0 || mine.CanLift {
		t.Fatalf("a moderator has no bans.lift: %+v", list)
	}
	if r := w.do("DELETE", "/api/bans/"+itoa(mine.ID), nil, nil, w.mod); r.Code != 403 {
		t.Fatalf("lift without bans.lift: %d", r.Code)
	}
	w.rbac.PutRole(rbac.Role{ID: "modplus", Name: "Moderator+", Perms: append(rbac.Templates()[1].Perms, rbac.BansLift)})
	ml := w.newUser("mlp", "modplus", tagScope("eu"))
	if r := w.do("DELETE", "/api/bans/"+itoa(all.ID), nil, nil, ml); r.Code != 403 {
		t.Fatalf("lifting a ban that reaches beyond the lifter's scope: %d", r.Code)
	}
	if r := w.do("DELETE", "/api/bans/"+itoa(mine.ID), nil, nil, ml); r.Code != 204 {
		t.Fatalf("lift a tag ban inside the scope: %d", r.Code)
	}
	if b, _ := w.bans.Get(mine.ID); b.LiftedBy != "mlp" {
		t.Fatal("lifted_by")
	}
	// a viewer neither bans nor lifts
	if r := w.do("DELETE", "/api/bans/"+itoa(all.ID), nil, nil, w.viewer); r.Code != 403 {
		t.Fatalf("viewer lifts: %d", r.Code)
	}
	if r := ban(w.viewer, map[string]any{"reach": "server", "serverId": w.eu1}); r.Code != 403 {
		t.Fatalf("viewer bans: %d", r.Code)
	}
}

func TestBanBySessionResolvesIdentifiersOnTheServer(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	sid := w.sessionID(w.mod, w.eu1)
	r := w.do("POST", "/api/bans", map[string]any{"sessionId": sid, "identifiers": []string{"hwid", "uuid"}, "reason": "spam", "reach": "server", "serverId": w.eu1}, nil, w.mod)
	if r.Code != 201 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	noSecrets(t, "ban response", string(r.Body))
	// the stored ban has the values; the identifier admin reads them
	var list []bans.Ban
	json.Unmarshal(w.do("GET", "/api/bans", nil, nil, w.admin).Body, &list)
	if len(list) != 1 || list[0].HWID != secretHWID || list[0].UUID != secretUUID || list[0].IP != "" || list[0].CreatedBy != "mod" {
		t.Fatalf("stored ban: %+v", list)
	}
	// a session of a server outside the moderator's scope cannot be named
	us := w.sessionID(w.admin, w.us1)
	if r := w.do("POST", "/api/bans", map[string]any{"sessionId": us, "identifiers": []string{"hwid"}, "reason": "x", "reach": "server", "serverId": w.eu1}, nil, w.mod); r.Code != 404 {
		t.Fatalf("session outside scope: %d", r.Code)
	}
	if r := w.do("POST", "/api/bans", map[string]any{"sessionId": 99999, "identifiers": []string{"hwid"}, "reason": "x", "reach": "server", "serverId": w.eu1}, nil, w.mod); r.Code != 404 {
		t.Fatalf("unknown session: %d", r.Code)
	}
	if r := w.do("POST", "/api/bans", map[string]any{"sessionId": sid, "identifiers": []string{"ip"}, "reason": "x", "reach": "server", "serverId": w.eu1}, nil, w.mod); r.Code != 201 {
		t.Fatalf("ip ban by session: %d %s", r.Code, r.Body)
	}
	if r := w.do("POST", "/api/bans", map[string]any{"sessionId": sid, "identifiers": []string{"bogus"}, "reason": "x", "reach": "server", "serverId": w.eu1}, nil, w.mod); r.Code != 400 {
		t.Fatalf("bad kind: %d", r.Code)
	}
}

func TestBanAliasKeys(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	// the same person returns with another PC (new HWID, same UUID)
	w.rcon.Emit("PLAYER", "Exit;", "GDI,5,Anna")
	w.joinPlayer("Anna", "5", "10.0.0.5", "other-hw-1-2-3", secretUUID)
	w.waitFor("second session", func() bool { _, n, _ := w.hist.Search(w.eu1, "", 10, 0); return n >= 2 })
	var rows []history.Session
	json.Unmarshal(w.do("GET", "/api/servers/"+w.eu1+"/history", nil, nil, w.mod).Body, &rows)
	if len(rows) < 2 || rows[0].Keys.UUID != rows[1].Keys.UUID || rows[0].Keys.HWID == rows[1].Keys.HWID {
		t.Fatalf("rows must share the uuid key and differ in hwid: %+v", rows)
	}
	body := map[string]any{"sessionId": rows[0].ID, "identifiers": []string{"hwid"}, "reason": "evading", "reach": "server", "serverId": w.eu1,
		"aliasKeys": []map[string]string{{"hwid": rows[1].Keys.HWID}}}
	if r := w.do("POST", "/api/bans", body, nil, w.mod); r.Code != 201 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	var list []bans.Ban
	json.Unmarshal(w.do("GET", "/api/bans", nil, nil, w.admin).Body, &list)
	got := map[string]bool{}
	for _, b := range list {
		got[b.HWID] = true
	}
	if len(list) != 2 || !got["other-hw-1-2-3"] || !got[secretHWID] {
		t.Fatalf("the alias must be banned too: %+v", list)
	}
	// an invented key is refused, and a key of a server the actor cannot see resolves to nothing
	body["aliasKeys"] = []map[string]string{{"hwid": "k_0000000000000000"}}
	if r := w.do("POST", "/api/bans", body, nil, w.mod); r.Code != 400 {
		t.Fatalf("invented alias key: %d", r.Code)
	}
	w.joinPlayer("Zed", "9", "10.9.9.9", "us-only-hw-9-9-9", "us-only-uuid-9-9")
	w.waitFor("us session", func() bool { _, n, _ := w.hist.Search(w.us1, "zed", 10, 0); return n >= 1 })
	body["aliasKeys"] = []map[string]string{{"hwid": w.keys.Key(privacy.KindHWID, "no-such-hw-1-2-3")}}
	if r := w.do("POST", "/api/bans", body, nil, w.mod); r.Code != 400 {
		t.Fatalf("unknown key: %d", r.Code)
	}
	body["aliasKeys"] = []map[string]string{{"hwid": w.keys.Key(privacy.KindHWID, "other-hw-1-2-3")}}
	delete(body, "sessionId")
	if r := w.do("POST", "/api/bans", body, nil, w.mod); r.Code != 400 {
		t.Fatalf("alias keys without a session: %d", r.Code)
	}
}

func TestTagBanIsEnforcedLive(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	// a ban for tag "vip" matches nobody yet: no server carries it
	b, err := w.bans.Create(bans.Input{Name: "Anna", Identity: bans.Identity{HWID: secretHWID}, Reach: bans.ReachTags, Tags: []string{"vip"}, Reason: "r"})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(400 * time.Millisecond)
	for _, c := range w.rcon.Commands() {
		if strings.Contains(c, "Kick ") {
			t.Fatalf("kicked before the tag exists: %s", c)
		}
	}
	// the server gains the tag: the next poll applies the ban
	w.do("PATCH", "/api/servers/"+w.us1, map[string]any{"tags": []string{"us", "vip"}}, nil, w.admin)
	w.waitFor("kick by tag ban", func() bool {
		for _, c := range w.rcon.Commands() {
			if strings.HasPrefix(c, "ForceKick pid5") {
				return true
			}
		}
		return false
	})
	time.Sleep(100 * time.Millisecond)
	if got, _ := w.bans.Get(b.ID); got.Hits != 0 {
		t.Fatal("she was on the server before the ban: removed, but she did not come back")
	}
}

// ---- sessions and streams end ----

func TestStreamsEndWhenAccessChanges(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ended := func(c string) chan struct{} {
		ch := make(chan struct{})
		go func() {
			w.sse("/api/events?server="+w.eu1, c, 8*time.Second)
			close(ch)
		}()
		time.Sleep(300 * time.Millisecond)
		return ch
	}
	wait := func(name string, ch chan struct{}) {
		select {
		case <-ch:
		case <-time.After(3 * time.Second):
			t.Fatalf("%s: the stream did not end", name)
		}
	}
	// a server's tags change
	ch := ended(w.mod)
	w.do("PATCH", "/api/servers/"+w.eu2, map[string]any{"tags": []string{"eu", "x"}}, nil, w.admin)
	wait("tag change", ch)
	if r := w.do("GET", "/api/auth/me", nil, nil, w.mod); r.Code != 401 {
		t.Fatalf("the session must have ended too: %d", r.Code)
	}
	// a binding changes
	c := w.loginAs("mod", "a-long-enough-pass")
	ch = ended(c)
	u, _ := w.au.UserOf(c)
	bs := w.rbac.BindingsOf(rbac.UserSubject(u.ID))
	if err := w.rbac.RemoveBinding(bs[0].ID); err != nil {
		t.Fatal(err)
	}
	wait("binding change", ch)
	// a user is disabled
	c = w.newUser("vtwo", rbac.RoleViewer, rbac.AllScope)
	ch = ended(c)
	u, _ = w.au.UserOf(c)
	w.au.SetDisabled(u.ID, true)
	wait("disabled", ch)
	if r := w.do("POST", "/api/auth/login", map[string]string{"username": "vtwo", "password": "a-long-enough-pass"}, nil, ""); r.Code != 401 {
		t.Fatalf("disabled user logs in: %d", r.Code)
	}
}

func TestFleetStreamFiltersPerSubscriber(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	_, body := w.sse("/api/events", w.mod, 500*time.Millisecond)
	if !strings.Contains(body, "EU One") || strings.Contains(body, "US One") {
		t.Fatalf("fleet stream of the moderator:\n%s", body)
	}
	if st, _ := w.sse("/api/events?server="+w.us1, w.mod, 300*time.Millisecond); st != 404 {
		t.Fatalf("events for a server outside scope: %d", st)
	}
	// a server added later in scope reaches the moderator, one outside does not, removal only for those who saw it
	done := make(chan string)
	go func() { _, b := w.sse("/api/events", w.mod, 1500*time.Millisecond); done <- b }()
	time.Sleep(300 * time.Millisecond)
	in := w.addNamed(w.admin, "EU Three", []string{"eu"})
	out := w.addNamed(w.admin, "US Two", []string{"us"})
	w.do("DELETE", "/api/servers/"+out, nil, nil, w.admin)
	w.do("DELETE", "/api/servers/"+in, nil, nil, w.admin)
	b := <-done
	if !strings.Contains(b, "EU Three") || strings.Contains(b, "US Two") || strings.Contains(b, `"id":"`+out+`"`) || !strings.Contains(b, `"id":"`+in+`"`) {
		t.Fatalf("stream:\n%s", b)
	}
}

// ---- me, login, audit, modlog ----

func TestMe(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	var me meBody
	r := w.do("GET", "/api/auth/me", nil, nil, w.mod)
	json.Unmarshal(r.Body, &me)
	if me.User != "mod" || len(me.GlobalPermissions) != 0 || len(me.Servers) != 2 || me.Servers[w.us1] != nil {
		t.Fatalf("moderator me: %s", r.Body)
	}
	if !contains(me.Servers[w.eu1], "players.ban") || contains(me.Servers[w.eu1], "players.view_identifiers") || me.Ban.All {
		t.Fatalf("moderator permissions: %s", r.Body)
	}
	if len(me.Ban.Tags) != 1 || me.Ban.Tags[0] != (tagCount{"eu", 2}) {
		t.Fatalf("ban tags: %+v", me.Ban)
	}
	me = meBody{}
	json.Unmarshal(w.do("GET", "/api/auth/me", nil, nil, w.admin).Body, &me)
	if me.User != "admin" || !me.Ban.All || !contains(me.GlobalPermissions, "servers.tags") || len(me.Servers) != 3 || len(me.Ban.Tags) != 2 {
		t.Fatalf("admin me: %+v", me)
	}
	me = meBody{}
	json.Unmarshal(w.do("GET", "/api/auth/me", nil, nil, w.ia).Body, &me)
	if len(me.GlobalPermissions) != 0 || len(me.Servers) != 1 || me.Ban.All || len(me.Ban.Tags) != 0 {
		t.Fatalf("scoped admin me (tag eu is also on eu2 which it cannot ban on): %+v", me)
	}
}

// m4: the create form unlocks a field by the rule of the backend (a grant on all servers), not by "some server".
func TestMeAllPermissionsMatchTheCreateRule(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	c := w.newUser("partial", rbac.RoleAdmin, tagScope("eu"))
	for name, want := range map[string]struct {
		c   string
		all bool
	}{"admin": {w.admin, true}, "admin on tag eu": {c, false}, "moderator": {w.mod, false}} {
		var me meBody
		json.Unmarshal(w.do("GET", "/api/auth/me", nil, nil, want.c).Body, &me)
		if contains(me.AllPermissions, "server.update") != want.all {
			t.Errorf("%s: allPermissions %v", name, me.AllPermissions)
		}
		// the same rule as POST /api/servers with autoUpdateWhenEmpty
		r := w.do("POST", "/api/servers", map[string]any{"name": "N" + name, "host": "127.0.0.1", "rconPort": 7777, "password": "x", "autoUpdateWhenEmpty": true}, nil, want.c)
		if (r.Code != 403) != want.all && want.c != w.mod {
			t.Errorf("%s: create with auto update answered %d", name, r.Code)
		}
	}
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func TestLoginByUsername(t *testing.T) {
	t.Parallel()
	e := setup(t)
	if r := e.do("POST", "/api/auth/login", map[string]string{"password": e.pw}, nil, ""); r.Code != 400 {
		t.Fatalf("no username: %d", r.Code)
	}
	if r := e.do("POST", "/api/auth/login", map[string]string{"username": "nobody", "password": e.pw}, nil, ""); r.Code != 401 || errCode(r.Body) != "invalid_credentials" {
		t.Fatalf("unknown user: %d %s", r.Code, r.Body)
	}
	if r := e.do("POST", "/api/auth/login", map[string]string{"username": "ADMIN", "password": e.pw}, nil, ""); r.Code != 204 {
		t.Fatalf("case-insensitive username: %d", r.Code)
	}
}

func TestAuditAndModlogActor(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.do("POST", "/api/auth/login", map[string]string{"username": "mod", "password": "wrong-wrong-wrong"}, nil, "")
	w.do("POST", "/api/servers/"+w.eu1+"/actions", map[string]any{"action": "kick", "playerId": "5", "text": "bye"}, nil, w.mod)
	w.do("POST", "/api/servers/"+w.eu1+"/actions", map[string]any{"action": "kill", "playerId": "5"}, nil, w.mod) // denied
	w.do("PATCH", "/api/servers/"+w.eu1, map[string]any{"name": "Renamed"}, nil, w.admin)
	w.do("GET", "/api/servers/"+w.eu1, nil, nil, w.ia)
	w.do("GET", "/api/servers/"+w.eu1, nil, nil, w.mod) // redacted: not an opening
	has := func(action, actor string) bool {
		for _, a := range one(w.audit.List(audit.Filter{Action: action})) {
			if a.Actor == actor || action == audit.LoginFailed && a.Actor == "" && a.Target == actor { // a failed login names the typed user in Target (I4)
				return true
			}
		}
		return false
	}
	for _, c := range [][2]string{{audit.Login, "mod"}, {audit.LoginFailed, "mod"}, {audit.PlayerAction, "mod"}, {audit.AccessDenied, "mod"},
		{audit.ServerUpdate, "admin"}, {audit.IdentifiersOpen, "ida"}, {audit.ServerCreate, "admin"}} {
		if !has(c[0], c[1]) {
			t.Errorf("no audit entry %s by %s: %+v", c[0], c[1], one(w.audit.List(audit.Filter{Limit: 50})))
		}
	}
	for _, a := range one(w.audit.List(audit.Filter{Action: audit.IdentifiersOpen})) {
		if a.Actor == "mod" || a.Actor == "viewer" {
			t.Errorf("an identifier opening by someone without the permission: %+v", a)
		}
	}
	time.Sleep(900 * time.Millisecond) // the moderation log is written in batches
	found := false
	for _, e := range one(w.hist.DayLog(w.eu1, time.Now())) {
		if e.Actor == "mod" && strings.Contains(e.Text, "Kick pid5") {
			found = true
		}
	}
	if !found {
		t.Fatalf("modlog entry with the actor missing: %+v", one(w.hist.DayLog(w.eu1, time.Now())))
	}
}

func TestUpdatesListOnlyVisibleServers(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	c := w.newUser("upd", rbac.RoleAdmin, tagScope("eu"))
	r := w.do("GET", "/api/updates", nil, nil, c)
	if r.Code != 200 || strings.Contains(string(r.Body), w.us1) || !strings.Contains(string(r.Body), w.eu1) {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
}

var _ = httptest.NewServer

func TestUpdateCommandHiddenWithoutItsPermission(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	if r := w.do("PATCH", "/api/servers/"+w.eu1, map[string]any{"updateCommand": "/bin/echo secret-update"}, nil, w.admin); r.Code != 200 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	before := len(w.auditRowsBy(audit.IdentifiersOpen, ""))
	for name, c := range map[string]string{"admin": w.admin, "moderator": w.mod, "scoped admin": w.ia} { // the list says that there is one, to everybody who sees the server
		r := w.do("GET", "/api/servers", nil, nil, c)
		var list []map[string]any
		json.Unmarshal(r.Body, &list)
		for _, s := range list {
			if s["updateCommandSet"] != (s["id"] == w.eu1) {
				t.Fatalf("%s: %v has updateCommandSet %v", name, s["id"], s["updateCommandSet"])
			}
		}
		if len(list) == 0 || strings.Contains(string(r.Body), "secret-update") {
			t.Fatalf("%s: %s", name, r.Body)
		}
	}
	if n := len(w.auditRowsBy(audit.IdentifiersOpen, "")); n != before {
		t.Fatalf("the list opened no identifiers, but wrote %d entries about it", n-before)
	}
	for name, c := range map[string]string{"moderator": w.mod, "scoped admin": w.ia} {
		r := w.do("GET", "/api/servers/"+w.eu1, nil, nil, c)
		if strings.Contains(string(r.Body), "secret-update") || !strings.Contains(string(r.Body), `"updateCommandSet":true`) {
			t.Errorf("%s: %s", name, r.Body)
		}
		_, body := w.sse("/api/events?server="+w.eu1, c, 500*time.Millisecond)
		if strings.Contains(body, "secret-update") {
			t.Errorf("%s: events leak the update command", name)
		}
	}
	if r := w.do("GET", "/api/servers/"+w.eu1, nil, nil, w.admin); !strings.Contains(string(r.Body), "secret-update") {
		t.Fatal("super admin sees it")
	}
}

func TestLogLinesNeedLogView(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.rbac.PutRole(rbac.Role{ID: "nolog", Name: "No log", Perms: []rbac.Perm{rbac.ServersView, rbac.HistoryView}})
	c := w.newUser("nolog", "nolog", rbac.AllScope)
	w.rcon.Emit("CHAT", "Say;", "GDI,5,Anna", "said:", "secret chat")
	if r := w.do("GET", "/api/servers/"+w.eu1+"/log", nil, nil, c); r.Code != 403 {
		t.Fatalf("log without log.view: %d", r.Code)
	}
	_, body := w.sse("/api/events?server="+w.eu1, c, 600*time.Millisecond)
	if strings.Contains(body, "event: line") || strings.Contains(body, "secret chat") {
		t.Fatalf("line events without log.view:\n%s", body)
	}
	if !strings.Contains(body, "event: detail") {
		t.Fatalf("detail still flows:\n%s", body)
	}
}

// Keys computed from caller-supplied values would let a caller confirm guesses.
func TestNoKeyOracles(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	// 1. chat: a moderator says an IP; the redacted line must carry no key
	w.do("POST", "/api/servers/"+w.eu1+"/actions", map[string]any{"action": "say", "text": "10.0.0.5"}, nil, w.mod)
	w.rcon.Emit("CHAT", "Say;", "GDI,5,Anna", "said:", "10.0.0.5", "from", "10.0.0.5")
	_, body := w.sse("/api/servers/"+w.eu1+"/log", w.mod, 700*time.Millisecond)
	if strings.Contains(body, "k_") || strings.Contains(body, "10.0.0.5") {
		t.Fatalf("chat line yields a key or leaks:\n%s", body)
	}
	// 2. a moderator cannot type identifier values at all (C1), and ban rows never carry keys
	r := w.do("POST", "/api/bans", map[string]any{"hwid": "guess-1-2-3", "reason": "x", "reach": "server", "serverId": w.eu1}, nil, w.mod)
	if r.Code != 403 {
		t.Fatalf("typed values without the permission: %d %s", r.Code, r.Body)
	}
	r = w.do("POST", "/api/bans", map[string]any{"hwid": "guess-1-2-3", "reason": "x", "reach": "server", "serverId": w.eu1}, nil, w.ia)
	if r.Code != 201 || strings.Contains(string(r.Body), "k_") || strings.Contains(string(w.do("GET", "/api/bans", nil, nil, w.mod).Body), "k_") {
		t.Fatalf("ban response: %d %s", r.Code, r.Body)
	}
	// 3. action output and game errors are redacted for callers without the permission
	w.rcon.SetHandler(func(cmd string) ([][]string, string) {
		if strings.HasPrefix(cmd, "Warn") {
			return nil, "no player 203.0.113.24"
		}
		return [][]string{{"ok 203.0.113.24"}}, ""
	})
	r = w.do("POST", "/api/servers/"+w.eu1+"/actions", map[string]any{"action": "message", "playerId": "5", "text": "hi"}, nil, w.mod)
	if strings.Contains(string(r.Body), "203.0.113.24") {
		t.Fatalf("action output leaks: %s", r.Body)
	}
	r = w.do("POST", "/api/servers/"+w.eu1+"/actions", map[string]any{"action": "warn", "playerId": "5", "text": "hi"}, nil, w.mod)
	if strings.Contains(string(r.Body), "203.0.113.24") {
		t.Fatalf("game error leaks: %s", r.Body)
	}
	r = w.do("POST", "/api/servers/"+w.eu1+"/actions", map[string]any{"action": "warn", "playerId": "5", "text": "hi"}, nil, w.ia)
	if !strings.Contains(string(r.Body), "203.0.113.24") {
		t.Fatalf("the identifier admin sees the raw error: %s", r.Body)
	}
}

// A permission counts on the server it was given for. Somebody who may do everything on one server and only look at
// another gets 403 there on every route that needs more than looking.
func TestRouteTablePermissionOfAnotherServerDoesNotCount(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.newUser("halfadmin", rbac.RoleAdmin, rbac.Scope{Kind: rbac.ScopeServers, Servers: []string{w.us1}})
	w.rbac.PutRole(rbac.Role{ID: "looker", Name: "Looker", Perms: []rbac.Perm{rbac.ServersView}})
	w.rbac.PutRole(rbac.Role{ID: "console", Name: "Console", Perms: []rbac.Perm{rbac.ConsoleRun}})
	for role, server := range map[string]string{"looker": w.eu1, "console": w.us1} {
		if _, err := w.rbac.AddBinding(role, rbac.UserSubject(w.userID("halfadmin")), rbac.Scope{Kind: rbac.ScopeServers, Servers: []string{server}}); err != nil {
			t.Fatal(err)
		}
	}
	c := w.loginAs("halfadmin", "a-long-enough-pass")
	n := 0
	for _, d := range w.srv.Routes() {
		if d.Scope != scopePath || d.Perm == rbac.ServersView { // those that only need looking check what else they need themselves
			continue
		}
		n++
		method, p, _ := strings.Cut(d.Pattern, " ")
		p = strings.NewReplacer("{id}", w.eu1, "{cmd}", "help", "{playerId}", "5").Replace(p)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		req, _ := http.NewRequestWithContext(ctx, method, w.ts.URL+p, nil)
		req.Header.Set("X-Panel", "1")
		req.AddCookie(&http.Cookie{Name: CookieName, Value: c})
		r, err := w.cl.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		cancel()
		if r.StatusCode != 403 {
			t.Errorf("%s with %s on another server only: %d", d.Pattern, d.Perm, r.StatusCode)
		}
	}
	if n < 6 {
		t.Fatalf("only %d routes", n)
	}
}
