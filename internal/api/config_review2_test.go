// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/audit"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/config"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
)

// Regression tests of the second security review of PR #55 (the configuration file). Each one started as a proof of
// concept that was red on b2ed772.

// carolSettings: carol holds only servers.view and server.settings on US One.
func carolSettings(t *testing.T, w *world) (cookie, id string) {
	t.Helper()
	settings, err := w.rbac.CreateRole(nil, "Settings only", []rbac.Perm{rbac.ServersView, rbac.ServerSettings})
	if err != nil {
		t.Fatal(err)
	}
	w.newUser("carol", "", rbac.Scope{})
	u, _ := w.au.UserByName("carol")
	w.rbac.AddBinding(settings.ID, rbac.UserSubject(u.ID), rbac.Scope{Kind: rbac.ScopeServers, Servers: []string{w.us1}})
	return w.loginAs("carol", "a-long-enough-pass"), u.ID
}

func flagFile(t *testing.T, w *world, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "commander.yaml")
	os.WriteFile(path, []byte(content), 0o600)
	w.srv.d.Config.FlagPath = path
	return path
}

// canBanOn says whether the account may ban on the server right now.
func (w *world) canBanOn(uid, name, server string) bool {
	in, _ := w.srv.d.Fleet.Get(server)
	return w.rbac.Principal(uid, name).Can(rbac.PlayersBan, server, in.Config().Tags)
}

func hasWarning(st config.Status, code string) bool {
	for _, wn := range st.Warnings {
		if wn.Code == code {
			return true
		}
	}
	return false
}

// R2-I1: a servers-scope binding of the file to a server name that does not exist (nothing waits, the file is refused)
// is not claimed by renaming a server onto the name (PoC TestPoC2ServersScopeClaimedByRename).
func TestServersScopeNameOfTheFileIsHeldAgainstARename(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	carol, cid := carolSettings(t, w)
	m := w.srv.d.Config
	flagFile(t, w, "version: 1\nbindings:\n  - role: Admin\n    user: carol\n    scope: {kind: servers, servers: [Paris]}\n")
	if st := m.Reload("start", nil, false); st.Error == nil {
		t.Fatal("the file naming a missing server is not refused")
	}
	if r := w.do("PATCH", "/api/servers/"+w.us1, map[string]any{"name": "Paris"}, nil, carol); r.Code != 403 || !strings.Contains(string(r.Body), "waiting_binding") {
		t.Fatalf("rename onto the held name: %d %s", r.Code, r.Body)
	}
	m.Reload("SIGHUP", nil, false)
	if w.canBanOn(cid, "carol", w.us1) {
		t.Fatal("carol can ban on US One")
	}
	// a direct Super admin may still take the name (the binding is then hers to grant)
	if r := w.do("PATCH", "/api/servers/"+w.us1, map[string]any{"name": "Paris"}, nil, w.admin); r.Code != 200 {
		t.Fatalf("super admin rename: %d %s", r.Code, r.Body)
	}
}

// R2-I1: create is held as well: whoever creates the server hands over the file's servers-scope binding.
func TestServersScopeNameOfTheFileIsHeldAgainstACreate(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.newUser("carol", "", rbac.Scope{})
	flagFile(t, w, "version: 1\nbindings:\n  - role: Admin\n    user: carol\n    scope: {kind: servers, servers: [Paris]}\n")
	w.srv.d.Config.Reload("start", nil, false)
	role, _ := w.rbac.CreateRole(nil, "Creator", []rbac.Perm{rbac.ServersCreate, rbac.ServersView})
	cr := w.newUser("creator", role.ID, rbac.AllScope)
	body := map[string]any{"name": "Paris", "host": "127.0.0.1", "rconPort": 1, "password": "pw", "runtime": "none"}
	if r := w.do("POST", "/api/servers", body, nil, cr); r.Code != 403 || !strings.Contains(string(r.Body), "waiting_binding") {
		t.Fatalf("create by servers.create only: %d %s", r.Code, r.Body)
	}
	if r := w.do("POST", "/api/servers", body, nil, w.admin); r.Code != 201 {
		t.Fatalf("create by a Super admin: %d %s", r.Code, r.Body)
	}
}

// R2-I1: a server that the file's scope names is deleted; the entry is a tombstone: the next server that takes the
// name never inherits the binding (PoC TestPoC2ServersScopeClaimedAfterDelete).
func TestServersScopeTombstoneAfterDelete(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	carol, cid := carolSettings(t, w)
	m, _ := w.hostFile(t, "version: 1\nbindings:\n  - role: Admin\n    user: carol\n    scope: {kind: servers, servers: [EU Two]}\n")
	if r := w.do("DELETE", "/api/servers/"+w.eu2, nil, nil, w.admin); r.Code != 204 {
		t.Fatalf("delete: %d %s", r.Code, r.Body)
	}
	st := m.Reload("SIGHUP", nil, false)
	if st.Error != nil || !hasWarning(st, "server_deleted") {
		t.Fatalf("the file is refused or the delete is not reported: %+v %+v", st.Error, st.Warnings)
	}
	carol = w.loginAs("carol", "a-long-enough-pass")
	if r := w.do("PATCH", "/api/servers/"+w.us1, map[string]any{"name": "EU Two"}, nil, carol); r.Code != 403 {
		t.Fatalf("rename onto the retired name: %d %s", r.Code, r.Body)
	}
	m.Reload("SIGHUP", nil, false)
	if w.canBanOn(cid, "carol", w.us1) {
		t.Fatal("carol can ban on US One")
	}
	// a Super admin creates a new EU Two: it does not inherit the entry either
	id := w.addNamed(w.admin, "EU Two", nil)
	m.Reload("SIGHUP", nil, false)
	if w.canBanOn(cid, "carol", id) {
		t.Fatal("the new server inherited the binding of the deleted one")
	}
	// and the same after a restart-like second reload of the stored pins
	if st := m.Reload("SIGHUP", nil, false); !hasWarning(st, "server_deleted") {
		t.Fatalf("the tombstone is gone after the second reload: %+v", st.Warnings)
	}
}

// R2-I1 even when the renamer ends up with no check hit (the name was renamed away first): ...ByRename after delete.
func TestServersScopeTombstoneSurvivesARenameOntoIt(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	_, cid := carolSettings(t, w)
	m, _ := w.hostFile(t, "version: 1\nbindings:\n  - role: Admin\n    user: carol\n    scope: {kind: servers, servers: [EU Two]}\n")
	w.do("DELETE", "/api/servers/"+w.eu2, nil, nil, w.admin)
	m.Reload("SIGHUP", nil, false)
	// even a Super admin who renames US One onto the name does not hand it carol's binding
	w.do("PATCH", "/api/servers/"+w.us1, map[string]any{"name": "EU Two"}, nil, w.admin)
	m.Reload("SIGHUP", nil, false)
	if w.canBanOn(cid, "carol", w.us1) {
		t.Fatal("the entry moved to the server that took the name")
	}
}

// R2-I1 with a stored upload by a Super admin (PoC TestPoC2ServersScopeClaimedAfterDeleteUpload).
func TestServersScopeTombstoneAfterDeleteUpload(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	_, cid := carolSettings(t, w)
	m := w.srv.d.Config
	if r := w.putConfig(w.admin, "version: 1\nbindings:\n  - role: Admin\n    user: carol\n    scope: {kind: servers, servers: [EU Two]}\n"); r.Code != 200 {
		t.Fatalf("upload: %d %s", r.Code, r.Body)
	}
	if r := w.do("DELETE", "/api/servers/"+w.eu2, nil, nil, w.admin); r.Code != 204 {
		t.Fatalf("delete: %d", r.Code)
	}
	st := m.Reload("SIGHUP", nil, false)
	if st.Error != nil || !hasWarning(st, "server_deleted") {
		t.Fatalf("%+v %+v", st.Error, st.Warnings)
	}
	carol := w.loginAs("carol", "a-long-enough-pass")
	w.do("PATCH", "/api/servers/"+w.us1, map[string]any{"name": "EU Two"}, nil, carol)
	m.Reload("SIGHUP", nil, false)
	if w.canBanOn(cid, "carol", w.us1) {
		t.Fatal("a Super admin's stored upload handed carol Admin on US One")
	}
}

// R2-I2: a name pinned to a live server is held against a rename, and the delete of the pinned server does not hand
// the file's tags to the server that took the name (PoC TestPoC2PinnedNameSquattedBeforeDelete).
func TestPinnedNameIsHeldAgainstARenameAndTheDelete(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	m, _ := w.hostFile(t, "version: 1\nserverTags:\n  - server: EU One\n    tags: [eu]\n    adopt: true\n")
	carol, cid := carolSettings(t, w)
	w.rbac.AddBinding(rbac.RoleAdmin, rbac.UserSubject(cid), tagScope("eu"))
	if r := w.do("PATCH", "/api/servers/"+w.eu1, map[string]any{"name": "EU Old"}, nil, w.admin); r.Code != 200 {
		t.Fatal(r.Code)
	}
	carol = w.loginAs("carol", "a-long-enough-pass")
	if r := w.do("PATCH", "/api/servers/"+w.us1, map[string]any{"name": "EU One"}, nil, carol); r.Code != 403 {
		t.Fatalf("rename onto the pinned name: %d %s", r.Code, r.Body)
	}
	m.Reload("SIGHUP", nil, false)
	if r := w.do("DELETE", "/api/servers/"+w.eu1, nil, nil, w.admin); r.Code != 204 {
		t.Fatal(r.Code)
	}
	if st := m.Reload("SIGHUP", nil, false); st.Error != nil || !hasWarning(st, "server_deleted") {
		t.Fatalf("%+v %+v", st.Error, st.Warnings)
	}
	if in, _ := w.srv.d.Fleet.Get(w.us1); len(in.Config().Tags) != 1 || in.Config().Tags[0] != "us" {
		t.Fatalf("US One tags: %v", in.Config().Tags)
	}
	if w.canBanOn(cid, "carol", w.us1) {
		t.Fatal("carol can ban on US One")
	}
	// renaming the pinned server back onto its own name needs no check
	w2 := newWorld(t)
	w2.hostFile(t, "version: 1\nserverTags:\n  - server: EU One\n    tags: [eu]\n    adopt: true\n")
	w2.do("PATCH", "/api/servers/"+w2.eu1, map[string]any{"name": "EU Old"}, nil, w2.admin)
	renamer := w2.authAdmin("renamer", rbac.ServersView, rbac.ServerSettings)
	if r := w2.do("PATCH", "/api/servers/"+w2.eu1, map[string]any{"name": "EU One"}, nil, renamer); r.Code != 200 {
		t.Fatalf("rename back onto the own pinned name: %d %s", r.Code, r.Body)
	}
}

// R2-m5: a shadow of a built-in role in a refused file does not weaken the hold (PoC TestPoC2ShadowRoleWeakensTheHold).
func TestShadowOfABuiltInRoleDoesNotWeakenTheHold(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	m := w.srv.d.Config
	path := flagFile(t, w, "version: 1\nroles:\n  - name: Super admin\n    permissions: [users.manage]\nbindings:\n  - role: Super admin\n    user: alice\n    scope: {kind: all}\n")
	if st := m.Reload("start", nil, false); st.Error == nil || !hasCode(st.Error.Problems, "builtin_role") {
		t.Fatalf("a role named like a built-in role is not refused: %+v", st.Error)
	}
	role, _ := w.rbac.CreateRole(nil, "Account manager", []rbac.Perm{rbac.UsersManage})
	um := w.newUser("umgr", role.ID, rbac.AllScope)
	if r := w.do("POST", "/api/users", map[string]any{"username": "alice"}, nil, um); r.Code != 403 {
		t.Fatalf("users.manage created the account the file makes Super admin: %d %s", r.Code, r.Body)
	}
	os.WriteFile(path, []byte("version: 1\nbindings:\n  - role: Super admin\n    user: alice\n    scope: {kind: all}\n"), 0o600)
	m.Reload("SIGHUP", nil, false)
	if len(superAdminsOf(w)) != 1 {
		t.Fatalf("super admins: %v", superAdminsOf(w))
	}
}

// R2-m5: a file role that shares its name with a role made in the UI is held to the strictest grant.
func TestShadowOfAUIRoleIsHeldToTheStrictestGrant(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.rbac.CreateRole(nil, "Helpers", []rbac.Perm{rbac.ServersView, rbac.LogView, rbac.UsersManage})
	m := w.srv.d.Config
	flagFile(t, w, "version: 1\nroles:\n  - name: Helpers\n    permissions: [servers.view]\nbindings:\n  - role: Helpers\n    user: alice\n    scope: {kind: all}\n")
	if st := m.Reload("start", nil, false); st.Error == nil || !hasCode(st.Error.Problems, "role_conflict") {
		t.Fatalf("%+v", st.Error)
	}
	role, _ := w.rbac.CreateRole(nil, "Viewer plus accounts", []rbac.Perm{rbac.ServersView, rbac.UsersManage})
	um := w.newUser("umgr", role.ID, rbac.AllScope)
	if r := w.do("POST", "/api/users", map[string]any{"username": "alice"}, nil, um); r.Code != 403 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
}

// R2-m7: an upload that removes the token bindings of a role needs MayManage over each token's owner.
func TestUploadRemovingTokenBindingsNeedsTheOwnersCeiling(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.newUser("bob", "", rbac.Scope{})
	file1 := "version: 1\nroles:\n  - name: Helpers\n    permissions: [servers.view, log.view]\nbindings:\n  - role: Helpers\n    user: bob\n    scope: {kind: all}\n"
	if r := w.putConfig(w.admin, file1); r.Code != 200 {
		t.Fatalf("upload: %d %s", r.Code, r.Body)
	}
	roleID := ""
	for _, r := range w.rbac.Roles() {
		if r.Name == "Helpers" {
			roleID = r.ID
		}
	}
	// carol is an Admin (more than the uploader) and binds a token to Helpers
	carolCookie := w.newUser("carol", rbac.RoleAdmin, rbac.AllScope)
	r := w.do("POST", "/api/tokens", map[string]any{"name": "ci", "bindings": []map[string]any{{"roleId": roleID, "scope": map[string]string{"kind": "all"}}}}, nil, carolCookie)
	if r.Code != 201 {
		t.Fatalf("token: %d %s", r.Code, r.Body)
	}
	var tk struct{ Info struct{ ID string } }
	json.Unmarshal(r.Body, &tk)
	up, _ := w.rbac.CreateRole(nil, "Uploader", []rbac.Perm{rbac.AuthManage, rbac.RBACManage, rbac.ServersView, rbac.LogView})
	mal := w.newUser("mallory", up.ID, rbac.AllScope)
	r = w.putConfig(mal, "version: 1\n")
	ps := problemsOf(t, r)
	if r.Code != 422 || !hasCode(ps, "forbidden_grant") {
		t.Fatalf("the upload that revokes a stronger owner's token: %d %s", r.Code, r.Body)
	}
	if tok, _, _ := w.au.TokenByID(tk.Info.ID); !tok.RevokedAt.IsZero() {
		t.Fatal("the token was revoked")
	}
	// a Super admin may
	if r := w.putConfig(w.admin, "version: 1\n"); r.Code != 200 {
		t.Fatalf("super admin: %d %s", r.Code, r.Body)
	}
	if tok, _, _ := w.au.TokenByID(tk.Info.ID); tok.RevokedAt.IsZero() {
		t.Fatal("the token is live although its role left the file")
	}
}

// R2-m10: the denied row of a refused hand-over names the permission that was missing.
func TestHandOverRefusalAuditsTheMissingPermission(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.hostFile(t, "version: 1\nserverTags:\n  - server: Brand New\n    tags: [eu]\n")
	role, _ := w.rbac.CreateRole(nil, "Creator", []rbac.Perm{rbac.ServersCreate})
	cr := w.newUser("creator", role.ID, rbac.AllScope)
	if r := w.do("POST", "/api/servers", map[string]any{"name": "Brand New", "host": "127.0.0.1", "rconPort": 1, "password": "pw", "runtime": "none"}, nil, cr); r.Code != 403 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	found := ""
	for _, e := range one(w.audit.List(audit.Filter{Limit: 100})) {
		if e.Action == audit.AccessDenied && strings.HasSuffix(e.Target, "/api/servers") {
			found = e.Detail
		}
	}
	if found != string(rbac.ServersTags) {
		t.Fatalf("denied row detail %q", found)
	}
}

// R2-m10: two names of the file that resolve to one server overwrite each other's tags: refused.
func TestTwoNamesOfOneServerAreRefused(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	m, path := w.hostFile(t, "version: 1\nserverTags:\n  - server: EU One\n    tags: [eu]\n    adopt: true\n")
	w.do("PATCH", "/api/servers/"+w.eu1, map[string]any{"name": "EU Old"}, nil, w.admin)
	os.WriteFile(path, []byte("version: 1\nserverTags:\n  - server: EU One\n    tags: [eu]\n    adopt: true\n  - server: EU Old\n    tags: [eu, extra]\n    adopt: true\n"), 0o600)
	st := m.Reload("SIGHUP", nil, false)
	if st.Error == nil || !hasCode(st.Error.Problems, "server_twice") {
		t.Fatalf("%+v", st.Error)
	}
}

// Guard (green before and after): an uploader that lost servers.tags is refused when a reload has a tag change to make.
func TestUploaderLosingServersTagsIsRefusedAtTheReload(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	role, _ := w.rbac.CreateRole(nil, "Uploader", []rbac.Perm{rbac.AuthManage, rbac.RBACManage, rbac.ServersTags, rbac.ServersView})
	mal := w.newUser("mallory", role.ID, rbac.AllScope)
	if r := w.putConfig(mal, "version: 1\nserverTags:\n  - server: EU One\n    tags: [eu]\n    adopt: true\n"); r.Code != 200 {
		t.Fatalf("upload %d %s", r.Code, r.Body)
	}
	w.rbac.UpdateRole(nil, role.ID, nil, []rbac.Perm{rbac.AuthManage, rbac.RBACManage, rbac.ServersView})
	w.do("DELETE", "/api/servers/"+w.eu1, nil, nil, w.admin)
	id := w.addNamed(w.admin, "EU One", nil)
	st := w.srv.d.Config.Reload("SIGHUP", nil, false)
	in, _ := w.srv.d.Fleet.Get(id)
	if len(in.Config().Tags) != 0 {
		t.Fatalf("the new EU One took tags %v (status %+v)", in.Config().Tags, st.Error)
	}
}

// R2-m9: a Super admin switches the stored upload back to host authority; the file is reloaded and the audit says so.
func TestConfigHostModeSwitch(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	status := func() (uploaded bool) {
		var out struct{ Status struct{ Uploaded bool } }
		json.Unmarshal(w.do("GET", "/api/config", nil, nil, w.admin).Body, &out)
		return out.Status.Uploaded
	}
	if r := w.do("POST", "/api/config/host-mode", nil, nil, w.admin); r.Code != 409 {
		t.Fatalf("with no stored file: %d %s", r.Code, r.Body)
	}
	if r := w.putConfig(w.admin, "version: 1\n"); r.Code != 200 {
		t.Fatalf("upload: %d %s", r.Code, r.Body)
	}
	if !status() {
		t.Fatal("the status does not say that the stored file is an upload")
	}
	mgr := w.authAdmin("mgr", rbac.RBACManage)
	if r := w.do("POST", "/api/config/host-mode", nil, nil, mgr); r.Code != 403 {
		t.Fatalf("auth.manage without Super admin: %d %s", r.Code, r.Body)
	}
	if !status() {
		t.Fatal("a refused switch changed the mode")
	}
	if r := w.do("POST", "/api/config/host-mode", nil, nil, w.admin); r.Code != 200 {
		t.Fatalf("super admin: %d %s", r.Code, r.Body)
	}
	if status() {
		t.Fatal("still an upload")
	}
	rows := 0
	for _, e := range one(w.audit.List(audit.Filter{Limit: 200})) {
		if e.Action == audit.ConfigHostMode && e.ActorID != "" {
			rows++
		}
	}
	if rows != 1 {
		t.Fatalf("%d audit rows", rows)
	}
	if r := w.do("POST", "/api/config/host-mode", nil, nil, w.admin); r.Code != 409 {
		t.Fatalf("a second switch: %d %s", r.Code, r.Body)
	}
}

// R2-m1 through the API: a file that does not parse is not shown, only its error.
func TestConfigGetShowsOnlyTheErrorOfAFileThatDoesNotParse(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	flagFile(t, w, "version: 1\nproviders: [{id: kc, clientSecret: super-secret-value,\n")
	w.srv.d.Config.Reload("start", nil, false)
	r := w.do("GET", "/api/config", nil, nil, w.admin)
	if strings.Contains(string(r.Body), "super-secret-value") {
		t.Fatalf("shown: %s", r.Body)
	}
	var out struct {
		Content      *string
		ContentError *config.Problem
	}
	json.Unmarshal(r.Body, &out)
	if out.Content != nil || out.ContentError == nil || out.ContentError.Line < 1 || out.ContentError.Column < 1 {
		t.Fatalf("%s", r.Body)
	}
}
