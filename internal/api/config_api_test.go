// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/audit"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/config"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
)

// authAdmin is an account with auth.manage and nothing else (not a Super admin).
func (e *testEnv) authAdmin(name string, extra ...rbac.Perm) string {
	e.t.Helper()
	role, err := e.rbac.CreateRole(nil, "Auth admin "+name, append([]rbac.Perm{rbac.AuthManage}, extra...))
	if err != nil {
		e.t.Fatal(err)
	}
	return e.newUser(name, role.ID, rbac.AllScope)
}

func (e *testEnv) putConfig(cookie, content string) resp {
	return e.do("PUT", "/api/config", map[string]string{"content": content}, nil, cookie)
}

func problemsOf(t *testing.T, r resp) []config.Problem {
	t.Helper()
	var b struct {
		Problems []config.Problem `json:"problems"`
	}
	json.Unmarshal(r.Body, &b)
	return b.Problems
}

const apiFile = `version: 1
settings:
  localLogin: true
  identifierRetentionDays: 14
roles:
  - name: Event moderator
    permissions: [servers.view, players.kick]
bindings:
  - role: Event moderator
    user: alice
    scope: {kind: tags, tags: [eu]}
providers:
  - id: kc
    kind: oidc
    name: Keycloak
    enabled: true
    issuer: https://sso.example.org/realms/main
    clientId: commander
    clientSecretFile: secrets/kc.secret
serverTags:
  - server: EU One
    tags: [eu]
`

func TestConfigRoutesAreAuthManageOnly(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	want := map[string]bool{"GET /api/config": true, "POST /api/config/validate": true, "PUT /api/config": true, "POST /api/config/reload": true,
		"GET /api/config/export": true, "PUT /api/config/retention": true}
	for _, d := range w.srv.Routes() {
		if want[d.Pattern] {
			if d.Perm != rbac.AuthManage || d.Scope != scopeNone {
				t.Errorf("%s: %s %s", d.Pattern, d.Perm, d.Scope)
			}
			delete(want, d.Pattern)
		}
	}
	if len(want) != 0 {
		t.Fatalf("not in the route table: %v", want)
	}
	// moderator, viewer, scoped admin and an account with rbac.manage only are refused, with a body that changes nothing
	rbacOnly := w.newUser("rbaconly", func() string {
		r, _ := w.rbac.CreateRole(nil, "RBAC only", []rbac.Perm{rbac.RBACManage})
		return r.ID
	}(), rbac.AllScope)
	for _, c := range []string{w.mod, w.viewer, w.ia, rbacOnly} {
		for _, rt := range [][2]string{{"GET", "/api/config"}, {"POST", "/api/config/validate"}, {"PUT", "/api/config"}, {"POST", "/api/config/reload"}, {"GET", "/api/config/export"}, {"PUT", "/api/config/retention"}} {
			var body any // a GET carries none (it is refused)
			if rt[0] != "GET" {
				body = map[string]any{"content": "version: 1\n", "days": 1}
			}
			if r := w.do(rt[0], rt[1], body, nil, c); r.Code != 403 {
				t.Errorf("%s %s: %d %s", rt[0], rt[1], r.Code, r.Body)
			}
		}
	}
	if r := w.do("GET", "/api/config", nil, nil, ""); r.Code != 401 {
		t.Errorf("no session: %d", r.Code)
	}
}

func TestConfigSetInTheUIAppliesStoresAndShows(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.newUser("alice", "", rbac.Scope{})
	os.MkdirAll(filepath.Join(w.srv.d.Config.DataDir, "secrets"), 0o700)
	os.WriteFile(filepath.Join(w.srv.d.Config.DataDir, "secrets", "kc.secret"), []byte("from-file\n"), 0o600)

	// invalid: 422 with the line, nothing stored
	r := w.putConfig(w.admin, "version: 1\nroles:\n  - name: X\n    permissions: [servers.fly]\n")
	ps := problemsOf(t, r)
	if r.Code != 422 || len(ps) != 1 || ps[0].Line != 4 || ps[0].Code != "unknown_permission" {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	if _, err := os.Stat(filepath.Join(w.srv.d.Config.DataDir, "config.yaml")); err == nil {
		t.Fatal("stored an invalid file")
	}
	// inline secret: a clear error that never repeats the secret
	r = w.putConfig(w.admin, strings.Replace(apiFile, "clientSecretFile: secrets/kc.secret", "clientSecret: hunter2hunter2", 1))
	if r.Code != 422 || strings.Contains(string(r.Body), "hunter2") || problemsOf(t, r)[0].Code != "inline_secret" {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	// validate answers the same without writing
	r = w.do("POST", "/api/config/validate", map[string]string{"content": apiFile}, nil, w.admin)
	var v struct {
		OK      bool             `json:"ok"`
		Changes []config.Change  `json:"changes"`
		Pending []config.Pending `json:"pending"`
		Probs   []config.Problem `json:"problems"`
	}
	json.Unmarshal(r.Body, &v)
	if r.Code != 200 || !v.OK || len(v.Changes) < 4 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	if _, ok := w.idp.Get("kc"); ok {
		t.Fatal("validate wrote")
	}

	r = w.putConfig(w.admin, apiFile)
	if r.Code != 200 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	if p, ok := w.idp.Get("kc"); !ok || !p.Managed || !p.Enabled {
		t.Fatalf("%+v", p)
	}
	fi, err := os.Stat(filepath.Join(w.srv.d.Config.DataDir, "config.yaml"))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("%v %v", err, fi)
	}
	// the audit log: one row per change by "config file", and the upload by the admin
	var fromFile, upload int
	for _, e := range one(w.audit.List(audit.Filter{Limit: 500})) {
		if e.Actor == audit.ConfigActor {
			fromFile++
		}
		if e.Action == audit.ConfigStore && e.Actor == "admin" {
			upload++
		}
	}
	if fromFile < 5 || upload != 1 {
		t.Fatalf("audit: %d rows by the file, %d uploads", fromFile, upload)
	}

	r = w.do("GET", "/api/config", nil, nil, w.admin)
	var g struct {
		Status        config.Status  `json:"status"`
		Content       string         `json:"content"`
		RetentionDays int            `json:"retentionDays"`
		Owned         []string       `json:"owned"`
		Managed       map[string]int `json:"managed"`
	}
	json.Unmarshal(r.Body, &g)
	if g.Status.Source != "ui" || g.Status.ReadOnly || g.RetentionDays != 14 || g.Managed["roles"] != 1 || g.Managed["providers"] != 1 || g.Managed["serverTags"] != 1 || !strings.Contains(g.Content, "Event moderator") || len(g.Owned) != 2 {
		t.Fatalf("%s", r.Body)
	}
	if strings.Contains(string(r.Body), "from-file") {
		t.Fatal("the secret is in the response")
	}

	// export: the UI-owned objects only, as a file that parses
	r = w.do("GET", "/api/config/export", nil, nil, w.admin)
	if r.Code != 200 || !strings.Contains(r.H.Get("Content-Type"), "yaml") || !strings.Contains(r.H.Get("Content-Disposition"), "attachment") {
		t.Fatalf("%d %v", r.Code, r.H)
	}
	if _, ps := config.Parse(r.Body); len(ps) != 0 {
		t.Fatalf("%v\n%s", ps, r.Body)
	}
}

func TestEditsOfManagedObjectsAreRefusedWith409(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	alice := w.newUser("alice", "", rbac.Scope{})
	_ = alice
	os.MkdirAll(filepath.Join(w.srv.d.Config.DataDir, "secrets"), 0o700)
	os.WriteFile(filepath.Join(w.srv.d.Config.DataDir, "secrets", "kc.secret"), []byte("s\n"), 0o600)
	if r := w.putConfig(w.admin, apiFile); r.Code != 200 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	var roleID string
	var bindingID int64
	for _, r := range w.rbac.Roles() {
		if r.Managed {
			roleID = r.ID
		}
	}
	for _, b := range w.rbac.Bindings() {
		if b.Managed {
			bindingID = b.ID
		}
	}
	managed := func(label string, r resp) {
		t.Helper()
		if r.Code != 409 || errCode(r.Body) != "managed_by_config" {
			t.Errorf("%s: %d %s", label, r.Code, r.Body)
		}
	}
	managed("patch role", w.do("PATCH", "/api/roles/"+roleID, map[string]any{"name": "Renamed"}, nil, w.admin))
	managed("2fa of role", w.do("PATCH", "/api/roles/"+roleID, map[string]any{"requireTwoFactor": true}, nil, w.admin))
	managed("delete role", w.do("DELETE", "/api/roles/"+roleID, nil, nil, w.admin))
	managed("delete binding", w.do("DELETE", fmt.Sprintf("/api/bindings/%d", bindingID), nil, nil, w.admin))
	managed("patch provider", w.do("PATCH", "/api/providers/kc", map[string]any{"name": "Other"}, nil, w.admin))
	managed("delete provider", w.do("DELETE", "/api/providers/kc", nil, nil, w.admin))
	managed("local login", w.do("PUT", "/api/auth/local-login", map[string]any{"enabled": false}, nil, w.admin))
	managed("retention", w.do("PUT", "/api/config/retention", map[string]any{"days": 3}, nil, w.admin))
	managed("tags", w.do("PATCH", "/api/servers/"+w.eu1, map[string]any{"tags": []string{"eu", "x"}}, nil, w.admin))
	// the same tags again are not a change; other fields stay editable
	if r := w.do("PATCH", "/api/servers/"+w.eu1, map[string]any{"tags": []string{"eu"}, "name": "EU One"}, nil, w.admin); r.Code != 200 {
		t.Errorf("unchanged tags: %d %s", r.Code, r.Body)
	}
	// objects the UI owns stay editable
	if r := w.do("PATCH", "/api/servers/"+w.eu2, map[string]any{"tags": []string{"eu", "x"}}, nil, w.admin); r.Code != 200 {
		t.Errorf("UI tags: %d %s", r.Code, r.Body)
	}
	if r := w.do("POST", "/api/roles", map[string]any{"name": "UI role", "permissions": []string{"servers.view"}}, nil, w.admin); r.Code != 201 {
		t.Errorf("UI role: %d %s", r.Code, r.Body)
	}
	// the lists carry the flag
	var l struct {
		Roles []struct {
			ID      string `json:"id"`
			Managed bool   `json:"managed"`
		} `json:"roles"`
	}
	json.Unmarshal(w.do("GET", "/api/roles", nil, nil, w.admin).Body, &l)
	var n int
	for _, r := range l.Roles {
		if r.Managed {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("roles flagged managed: %d", n)
	}
	// nothing changed
	if r, _ := w.rbac.Role(roleID); r.Name != "Event moderator" {
		t.Fatal("the managed role changed")
	}
}

func TestConfigFromFlagIsReadOnlyAndReloadWorks(t *testing.T) {
	t.Parallel()
	e := setup(t)
	admin := e.login()
	path := filepath.Join(t.TempDir(), "commander.yaml")
	os.WriteFile(path, []byte("version: 1\nroles:\n  - name: One\n    permissions: [servers.view]\n"), 0o600)
	e.srv.d.Config.FlagPath = path
	if r := e.putConfig(admin, "version: 1\n"); r.Code != 409 || errCode(r.Body) != "config_readonly" {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	r := e.do("POST", "/api/config/reload", nil, nil, admin)
	if r.Code != 200 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	var found bool
	for _, ro := range e.rbac.Roles() {
		found = found || ro.Name == "One"
	}
	if !found {
		t.Fatal("the reload did not apply the file")
	}
	// a bad file: the button answers with the error, the role stays
	os.WriteFile(path, []byte("version: 1\nroles:\n  - name: Two\n    permissions: [nope]\n"), 0o600)
	r = e.do("POST", "/api/config/reload", nil, nil, admin)
	var b struct {
		Status config.Status `json:"status"`
	}
	json.Unmarshal(r.Body, &b)
	if b.Status.Error == nil || b.Status.Error.Problems[0].Line != 4 || !b.Status.ReadOnly || b.Status.Path != path {
		t.Fatalf("%s", r.Body)
	}
	g := e.do("GET", "/api/config", nil, nil, admin)
	if !strings.Contains(string(g.Body), `"line":4`) {
		t.Fatalf("%s", g.Body)
	}
}

func TestUploadCannotGrantMoreThanTheUploaderHoldsOverTheAPI(t *testing.T) {
	t.Parallel()
	e := setup(t)
	e.login()
	c := e.authAdmin("authonly", rbac.RBACManage)
	e.newUser("victim", "", rbac.Scope{})
	r := e.putConfig(c, "version: 1\nbindings:\n  - role: Super admin\n    user: victim\n    scope: {kind: all}\n")
	ps := problemsOf(t, r)
	if r.Code != 422 || len(ps) != 1 || ps[0].Code != "forbidden_grant" || ps[0].Line != 3 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	// roles and bindings need rbac.manage; settings alone need only auth.manage
	only := e.authAdmin("authalone")
	if r = e.putConfig(only, "version: 1\nroles:\n  - name: R\n    permissions: [servers.view]\n"); r.Code != 422 || problemsOf(t, r)[0].Code != "forbidden_grant" {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	if r = e.putConfig(only, "version: 1\nsettings:\n  identifierRetentionDays: 5\n"); r.Code != 200 {
		t.Fatalf("settings only: %d %s", r.Code, r.Body)
	}
}

func TestRetentionSetInTheUI(t *testing.T) {
	t.Parallel()
	e := setup(t)
	admin := e.login()
	if r := e.do("PUT", "/api/config/retention", map[string]any{"days": 30}, nil, admin); r.Code != 200 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	if r := e.do("PUT", "/api/config/retention", map[string]any{"days": -1}, nil, admin); r.Code != 400 {
		t.Fatalf("%d", r.Code)
	}
	if r := e.do("PUT", "/api/config/retention", map[string]any{"days": 99999}, nil, admin); r.Code != 400 {
		t.Fatalf("%d", r.Code)
	}
	var g struct {
		RetentionDays int `json:"retentionDays"`
	}
	json.Unmarshal(e.do("GET", "/api/config", nil, nil, admin).Body, &g)
	if g.RetentionDays != 30 || e.st.Setting("identifier_retention_days") != "30" {
		t.Fatalf("%+v", g)
	}
}

func within(t *testing.T, what string, d time.Duration, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); fn() }()
	select {
	case <-done:
	case <-time.After(d):
		t.Fatalf("%s: stuck (a lock-order deadlock?)", what)
	}
}

// A background reload (the poll, SIGHUP) and the routes take the same locks in the same order.
func TestReloadsAndUploadsDoNotDeadlock(t *testing.T) {
	t.Parallel()
	e := setup(t)
	admin := e.login()
	files := []string{"version: 1\nroles:\n  - name: A\n    permissions: [servers.view]\n", "version: 1\nroles:\n  - name: B\n    permissions: [servers.view]\n"}
	if r := e.putConfig(admin, files[0]); r.Code != 200 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	stop := make(chan struct{})
	var bg sync.WaitGroup
	bg.Add(1)
	go func() {
		defer bg.Done()
		for {
			select {
			case <-stop:
				return
			default:
				e.srv.d.Config.Reload("file change", nil, false)
			}
		}
	}()
	within(t, "50 uploads and reloads against a background reload", 30*time.Second, func() {
		for i := 0; i < 50; i++ {
			if r := e.putConfig(admin, files[i%2]); r.Code != 200 {
				t.Errorf("put %d: %d %s", i, r.Code, r.Body)
			}
			if i%5 == 0 {
				e.do("POST", "/api/config/reload", nil, nil, admin)
			}
		}
	})
	close(stop)
	bg.Wait()
}

// Dropping a provider disables its accounts, which revokes their tokens, which takes the rbac lock again.
func TestRemovingAProviderWithATokenOwnerDoesNotDeadlock(t *testing.T) {
	t.Parallel()
	e := setup(t)
	e.login()
	os.MkdirAll(filepath.Join(e.srv.d.Config.DataDir, "secrets"), 0o700)
	os.WriteFile(filepath.Join(e.srv.d.Config.DataDir, "secrets", "kc.secret"), []byte("s\n"), 0o600)
	withProvider := "version: 1\nproviders:\n  - id: kc\n    kind: oidc\n    name: KC\n    issuer: https://a.example\n    clientId: c\n    clientSecretFile: secrets/kc.secret\n"
	if _, ps, err := e.srv.d.Config.Set([]byte(withProvider), nil, false); err != nil || len(ps) != 0 {
		t.Fatalf("%v %v", err, ps)
	}
	u, _, err := e.au.ProviderUser("kc", "subject-1", "Pat")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.au.CreateToken("ci", u.ID, u.ID, time.Hour); err != nil {
		t.Fatal(err)
	}
	within(t, "removing the provider", 15*time.Second, func() {
		if _, ps, err := e.srv.d.Config.Set([]byte("version: 1\n"), nil, false); err != nil || len(ps) != 0 {
			t.Errorf("%v %v", err, ps)
		}
	})
	if got, _ := e.au.UserByID(u.ID); !got.Disabled {
		t.Fatal("the provider's account is still enabled")
	}
	for _, tk := range one(e.au.Tokens(u.ID, false)) {
		if tk.RevokedAt.IsZero() {
			t.Fatal("the account's token is still live")
		}
	}
}
