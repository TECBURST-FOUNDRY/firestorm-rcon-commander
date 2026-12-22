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

// Regression tests of the security review of PR #55 (the configuration file). Each one started as a proof of
// concept that was red on the reviewed head.

func superAdminsOf(w *world) []string {
	var out []string
	for _, b := range w.rbac.Bindings() {
		if b.RoleID == rbac.RoleSuperAdmin {
			out = append(out, b.Subject)
		}
	}
	return out
}

func hasCode(ps []config.Problem, code string) bool {
	for _, p := range ps {
		if p.Code == code {
			return true
		}
	}
	return false
}

func problemMessages(ps []config.Problem) string {
	var s []string
	for _, p := range ps {
		s = append(s, p.Code+": "+p.Message)
	}
	return strings.Join(s, " | ")
}

// hostFile makes path the -config file and applies it once, as the host.
func (w *world) hostFile(t *testing.T, content string) (*config.Manager, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "commander.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	m := w.srv.d.Config
	m.FlagPath = path
	if st := m.Reload("start", nil, false); st.Error != nil {
		t.Fatalf("host file refused: %s", problemMessages(st.Error.Problems))
	}
	return m, path
}

const ghostSuperAdmin = "version: 1\nbindings:\n  - role: Super admin\n    user: ghost\n    scope: {kind: all}\n"

// C1: an upload may not name a user that does not exist (PoC TestPoCPendingBindingInUploadMintsSuperAdmin).
func TestUploadRefusesBindingOfUnknownUser(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	mal := w.authAdmin("mallory", rbac.UsersManage)
	before := superAdminsOf(w)
	r := w.putConfig(mal, ghostSuperAdmin)
	if r.Code != 422 {
		t.Fatalf("upload: %d %s", r.Code, r.Body)
	}
	ps := problemsOf(t, r)
	if !hasCode(ps, "unknown_user") || !strings.Contains(problemMessages(ps), "create the user first") || ps[0].Line != 4 {
		t.Fatalf("problems: %s", problemMessages(ps))
	}
	// she creates the account and presses the button: nothing was stored, nothing is applied
	if r := w.do("POST", "/api/users", map[string]any{"username": "ghost"}, nil, mal); r.Code != 201 {
		t.Fatalf("create: %d %s", r.Code, r.Body)
	}
	w.do("POST", "/api/config/reload", nil, nil, mal)
	if got := superAdminsOf(w); len(got) != len(before) {
		t.Fatalf("super admins %v -> %v", before, got)
	}
	if _, err := os.Stat(filepath.Join(w.srv.d.Config.DataDir, config.StoredFile)); err == nil {
		t.Fatal("a refused upload was stored")
	}
}

// C1b: the 30 s retry has nothing to apply after a refused upload (PoC TestPoCPendingBindingRetryActsAsHost).
func TestUploadNothingWaitsForTheRetry(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	mal := w.authAdmin("mallory", rbac.UsersManage)
	before := len(superAdminsOf(w))
	if r := w.putConfig(mal, ghostSuperAdmin); r.Code != 422 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	if _, err := w.au.CreateUser("ghost", "", "ghost-long-password-1"); err != nil {
		t.Fatal(err)
	}
	st := w.srv.d.Config.Reload("waiting users", nil, false)
	if st.Changes != 0 || len(superAdminsOf(w)) != before {
		t.Fatalf("retry applied something: changes=%d", st.Changes)
	}
}

// C1: serverTags of an upload may not name a server that does not exist (PoC TestPoCPendingServerTagsSkipServersTags).
func TestUploadRefusesTagsOfUnknownServer(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	mal := w.authAdmin("mallory")
	r := w.putConfig(mal, "version: 1\nserverTags:\n  - server: New One\n    tags: [eu]\n")
	ps := problemsOf(t, r)
	if r.Code != 422 || !hasCode(ps, "unknown_server") || !strings.Contains(problemMessages(ps), "create the server first") {
		t.Fatalf("%d %s", r.Code, problemMessages(ps))
	}
	id := w.addNamed(w.admin, "New One", nil)
	w.srv.d.Config.Reload("waiting users", nil, false)
	if in, _ := w.srv.d.Fleet.Get(id); len(in.Config().Tags) != 0 {
		t.Fatalf("tags %v", in.Config().Tags)
	}
}

const looker = "version: 1\nroles:\n  - name: Looker\n    permissions: [servers.view]\nbindings:\n  - role: Looker\n    user: bob\n    scope: {kind: all}\n"

// C1: a stored upload is applied again as its uploader, with that account's current grants.
func TestStoredUploadRunsAsItsUploader(t *testing.T) {
	t.Parallel()
	setup := func(t *testing.T) (*world, string, string) {
		w := newWorld(t)
		w.newUser("bob", "", rbac.Scope{})
		mal := w.authAdmin("mallory", rbac.RBACManage, rbac.ServersView)
		if r := w.putConfig(mal, looker); r.Code != 200 {
			t.Fatalf("upload: %d %s", r.Code, r.Body)
		}
		return w, mal, w.userID("mallory")
	}
	refused := func(t *testing.T, w *world, code string) {
		t.Helper()
		for _, trigger := range []string{"start", "SIGHUP", "waiting users"} {
			st := w.srv.d.Config.Reload(trigger, nil, false)
			if st.Error == nil || !hasCode(st.Error.Problems, code) {
				t.Fatalf("%s: status %+v", trigger, st.Error)
			}
		}
		bobID := w.userID("bob")
		if len(w.rbac.BindingsOf(rbac.UserSubject(bobID))) != 1 {
			t.Fatal("the last good state did not stay")
		}
		// the UI shows why
		r := w.do("GET", "/api/config", nil, nil, w.admin)
		if !strings.Contains(string(r.Body), code) {
			t.Fatalf("GET /api/config does not say why: %s", r.Body)
		}
	}
	t.Run("still holds auth.manage", func(t *testing.T) {
		t.Parallel()
		w, _, _ := setup(t)
		if st := w.srv.d.Config.Reload("start", nil, false); st.Error != nil {
			t.Fatalf("%s", problemMessages(st.Error.Problems))
		}
	})
	t.Run("gone", func(t *testing.T) {
		t.Parallel()
		w, _, id := setup(t)
		w.rbac.RemoveSubject(rbac.UserSubject(id))
		if err := w.au.DeleteUser(id); err != nil {
			t.Fatal(err)
		}
		refused(t, w, "uploader_gone")
	})
	t.Run("disabled", func(t *testing.T) {
		t.Parallel()
		w, _, id := setup(t)
		if err := w.au.SetDisabled(id, true); err != nil {
			t.Fatal(err)
		}
		refused(t, w, "uploader_disabled")
		// a Super admin re-uploads and takes the file over
		if r := w.putConfig(w.admin, looker); r.Code != 200 {
			t.Fatalf("takeover: %d %s", r.Code, r.Body)
		}
		if st := w.srv.d.Config.Reload("SIGHUP", nil, false); st.Error != nil {
			t.Fatalf("after the takeover: %s", problemMessages(st.Error.Problems))
		}
	})
	t.Run("lost auth.manage", func(t *testing.T) {
		t.Parallel()
		w, _, _ := setup(t)
		for _, ro := range w.rbac.Roles() {
			if ro.Name == "Auth admin mallory" {
				if err := w.rbac.UpdateRole(nil, ro.ID, nil, []rbac.Perm{rbac.RBACManage, rbac.ServersView}); err != nil {
					t.Fatal(err)
				}
			}
		}
		refused(t, w, "uploader_no_access")
	})
	t.Run("rows carry the uploader", func(t *testing.T) {
		t.Parallel()
		w, _, id := setup(t)
		n := 0
		for _, e := range one(w.audit.List(audit.Filter{Limit: 500})) {
			if e.Actor == audit.ConfigActor && (e.Action == audit.RoleCreate || e.Action == audit.BindingAdd) {
				n++
				if e.ActorID != id {
					t.Errorf("%s row has actor id %q, want the uploader %q", e.Action, e.ActorID, id)
				}
			}
		}
		if n != 2 {
			t.Fatalf("%d rows", n)
		}
	})
}

// I2: only a file on disk sets the public URL (PoC TestPoCUploadSetsPublicURLForNextStart).
func TestUploadRefusesPublicURL(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	mal := w.authAdmin("mallory")
	r := w.putConfig(mal, "version: 1\nsettings:\n  publicUrl: https://evil.example\n")
	if r.Code != 422 || !hasCode(problemsOf(t, r), "public_url_upload") {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	if got := config.PublicURLOf(filepath.Join(w.srv.d.Config.DataDir, config.StoredFile)); got != "" {
		t.Fatalf("stored public URL %q", got)
	}
}

// I1: an upload names only secrets/<its own id>.secret (PoC TestPoCUploadReusesAnotherProvidersSecret).
func TestUploadSecretOnlyOfItsOwnProvider(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	mal := w.authAdmin("mallory")
	dir := filepath.Join(w.srv.d.Config.DataDir, "secrets")
	os.MkdirAll(dir, 0o700)
	os.WriteFile(filepath.Join(dir, "discord.secret"), []byte("real-discord-client-secret\n"), 0o600)
	os.WriteFile(filepath.Join(dir, "evil.secret"), []byte("evils-own-secret\n"), 0o600)
	prov := func(file string) string {
		return "version: 1\nproviders:\n  - id: evil\n    kind: oidc\n    name: Evil\n    issuer: https://attacker.example\n    clientId: x\n    clientSecretFile: " + file + "\n"
	}
	r := w.putConfig(mal, prov("secrets/discord.secret"))
	if r.Code != 422 || !hasCode(problemsOf(t, r), "secret_file_provider") {
		t.Fatalf("another provider's file: %d %s", r.Code, r.Body)
	}
	if w.srv.d.IDP.SecretEquals("evil", "real-discord-client-secret") {
		t.Fatal("provider evil holds the Discord secret")
	}
	// the same content under its own name is a shared secret too
	os.WriteFile(filepath.Join(dir, "evil.secret"), []byte("real-discord-client-secret\n"), 0o600)
	if r := w.putConfig(w.admin, "version: 1\nproviders:\n  - id: discord\n    kind: discord\n    name: Discord\n    guildId: \"123456789\"\n    clientId: d\n    clientSecretFile: secrets/discord.secret\n"); r.Code != 200 {
		t.Fatalf("discord upload: %d %s", r.Code, r.Body)
	}
	r = w.putConfig(mal, prov("secrets/evil.secret"))
	if r.Code != 422 || !hasCode(problemsOf(t, r), "secret_shared") {
		t.Fatalf("a secret another provider uses: %d %s", r.Code, r.Body)
	}
	os.WriteFile(filepath.Join(dir, "evil.secret"), []byte("evils-own-secret\n"), 0o600)
	if r := w.putConfig(mal, prov("secrets/evil.secret")); r.Code != 200 {
		t.Fatalf("its own file: %d %s", r.Code, r.Body)
	}
}

// m1: validate answers the same for every secret file it may not read (PoC TestPoCValidateIsAFileExistenceOracle).
func TestValidateIsNoFileExistenceOracle(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	mal := w.authAdmin("mallory")
	os.MkdirAll(filepath.Join(w.srv.d.Config.DataDir, "secrets"), 0o700)
	tmpl := "version: 1\nproviders:\n  - id: kc\n    kind: oidc\n    name: K\n    issuer: https://sso.example.org\n    clientId: c\n    clientSecretFile: PATH\n"
	var msgs []string
	for _, p := range []string{"/etc/passwd", "/etc/does-not-exist-xyz", "/proc/1/environ", "/proc/999999/environ", "../../../etc/passwd", "secrets/missing.secret", "secrets/../../etc/passwd", "secrets/kc.secret"} {
		r := w.do("POST", "/api/config/validate", map[string]string{"content": strings.Replace(tmpl, "PATH", p, 1)}, nil, mal)
		var b struct{ Problems []config.Problem }
		json.Unmarshal(r.Body, &b)
		for _, pr := range b.Problems {
			if strings.HasPrefix(pr.Code, "secret_file") {
				msgs = append(msgs, strings.ReplaceAll(pr.Message, p, "<path>"))
			}
		}
	}
	if len(msgs) != 8 {
		t.Fatalf("answers: %q", msgs)
	}
	// every path but secrets/kc.secret is refused by its name; that one is missing, and says the same as a path outside
	for _, m := range msgs[:7] {
		if m != msgs[0] {
			t.Fatalf("different answers: %q", msgs)
		}
	}
	if !strings.Contains(msgs[7], "may only name an existing file in the secrets directory") {
		t.Fatalf("a missing file in the secrets directory: %q", msgs[7])
	}
}

// m6: GET /api/config never shows an inline secret of a refused file.
func TestConfigGetRedactsInlineSecrets(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	path := filepath.Join(t.TempDir(), "c.yaml")
	body := "version: 1\nproviders:\n  - id: kc\n    kind: oidc\n    name: K # comment\n    issuer: https://sso.example.org\n    clientId: c\n    clientSecret: super-secret-value\n"
	os.WriteFile(path, []byte(body), 0o600)
	m := w.srv.d.Config
	m.FlagPath = path
	if st := m.Reload("start", nil, false); st.Error == nil || !hasCode(st.Error.Problems, "inline_secret") {
		t.Fatalf("not refused")
	}
	r := w.do("GET", "/api/config", nil, nil, w.admin)
	if strings.Contains(string(r.Body), "super-secret-value") {
		t.Fatalf("the secret is shown: %s", r.Body)
	}
	var out struct{ Content string }
	json.Unmarshal(r.Body, &out)
	if strings.Count(out.Content, "\n") != strings.Count(body, "\n") || !strings.Contains(out.Content, "# comment") || !strings.Contains(out.Content, "clientSecret:") {
		t.Fatalf("line numbers or the rest of the file changed: %q", out.Content)
	}
}

// m7: the check of a pasted file in -config mode reads secrets next to the -config file.
func TestValidateInFlagModeUsesTheFlagDirectory(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "secrets"), 0o700)
	os.WriteFile(filepath.Join(dir, "secrets", "kc.secret"), []byte("s3\n"), 0o600)
	w.hostFile(t, "version: 1\n")
	m := w.srv.d.Config
	m.FlagPath = filepath.Join(dir, "commander.yaml")
	mal := w.authAdmin("mallory")
	file := "version: 1\nproviders:\n  - id: kc\n    kind: oidc\n    name: K\n    issuer: https://sso.example.org\n    clientId: c\n    clientSecretFile: secrets/kc.secret\n"
	r := w.do("POST", "/api/config/validate", map[string]string{"content": file}, nil, mal)
	var b struct {
		OK       bool
		Problems []config.Problem
	}
	json.Unmarshal(r.Body, &b)
	if !b.OK {
		t.Fatalf("check disagrees with the apply: %s", problemMessages(b.Problems))
	}
}

// C2: a user name that the file keeps waiting for is not claimed by an account manager (PoC
// TestPoCHostFileWaitingUserTakenByUsersManage).
func TestWaitingFileBindingIsNotTakenByUsersManage(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	m, _ := w.hostFile(t, "version: 1\nbindings:\n  - role: Super admin\n    user: alice\n    scope: {kind: all}\n")
	role, _ := w.rbac.CreateRole(nil, "Account manager", []rbac.Perm{rbac.UsersManage})
	um := w.newUser("umgr", role.ID, rbac.AllScope)
	before := len(superAdminsOf(w))
	r := w.do("POST", "/api/users", map[string]any{"username": "alice"}, nil, um)
	if r.Code != 403 || !strings.Contains(string(r.Body), "waiting_binding") || !strings.Contains(string(r.Body), "Super admin") {
		t.Fatalf("create: %d %s", r.Code, r.Body)
	}
	if _, ok := w.au.UserByName("alice"); ok {
		t.Fatal("the account exists")
	}
	m.Reload("waiting users", nil, false)
	if len(superAdminsOf(w)) != before {
		t.Fatal("alice became Super admin")
	}
	// a direct Super admin may create her; the retry then binds her
	if r := w.do("POST", "/api/users", map[string]any{"username": "alice"}, nil, w.admin); r.Code != 201 {
		t.Fatalf("super admin create: %d %s", r.Code, r.Body)
	}
	if st := m.Reload("waiting users", nil, false); st.Error != nil || len(superAdminsOf(w)) != before+1 {
		t.Fatalf("not bound: %+v", st.Error)
	}
}

// C2: the invite gate checks the file's bindings of the name again when the invite is accepted.
func TestInviteAcceptChecksFileBindingsOfTheName(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	m, path := w.hostFile(t, "version: 1\n")
	role, _ := w.rbac.CreateRole(nil, "Account manager", []rbac.Perm{rbac.UsersManage})
	um := w.newUser("umgr", role.ID, rbac.AllScope)
	r := w.do("POST", "/api/users", map[string]any{"username": "dave"}, nil, um)
	if r.Code != 201 {
		t.Fatalf("create: %d %s", r.Code, r.Body)
	}
	var cr struct {
		Invite struct{ Token string } `json:"invite"`
	}
	json.Unmarshal(r.Body, &cr)
	// the host adds a binding for the name on disk; the reload has not run yet
	os.WriteFile(path, []byte("version: 1\nbindings:\n  - role: Super admin\n    user: dave\n    scope: {kind: all}\n"), 0o600)
	r = w.do("POST", "/api/invite/accept", map[string]string{"token": cr.Invite.Token, "password": "dave-long-password-1"}, nil, "")
	if r.Code == 204 || r.Code == 200 {
		t.Fatalf("accepted: %d", r.Code)
	}
	_ = m
}

// m10: an account the file binds is not deleted in the UI.
func TestDeleteUserHoldingFileBindingsIs409(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.newUser("bob", "", rbac.Scope{})
	w.hostFile(t, "version: 1\nroles:\n  - name: Looker\n    permissions: [servers.view]\nbindings:\n  - role: Looker\n    user: bob\n    scope: {kind: all}\n")
	r := w.do("DELETE", "/api/users/"+w.userID("bob"), nil, nil, w.admin)
	if r.Code != 409 || !strings.Contains(string(r.Body), "managed_by_config") {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	if _, ok := w.au.UserByName("bob"); !ok {
		t.Fatal("bob is gone")
	}
}

// C2: a server that a file entry waits for is created only by someone who may give it those tags and scopes.
func TestWaitingServerEntryChecksTheCreator(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.newUser("bob", "", rbac.Scope{})
	w.hostFile(t, "version: 1\nserverTags:\n  - server: Brand New\n    tags: [eu]\nbindings:\n  - role: Moderator\n    user: bob\n    scope: {kind: tags, tags: [eu]}\n")
	create := func(c string) resp {
		return w.do("POST", "/api/servers", map[string]any{"name": "Brand New", "host": "127.0.0.1", "rconPort": w.rcon.Port(), "password": "pw", "runtime": "none"}, nil, c)
	}
	mk := func(name string, perms ...rbac.Perm) string {
		role, err := w.rbac.CreateRole(nil, name, perms)
		if err != nil {
			t.Fatal(err)
		}
		return w.newUser(name, role.ID, rbac.AllScope)
	}
	noTags := mk("creator1", rbac.ServersCreate)
	if r := create(noTags); r.Code != 403 || !strings.Contains(string(r.Body), "waiting") {
		t.Fatalf("without servers.tags: %d %s", r.Code, r.Body)
	}
	tagsOnly := mk("creator2", rbac.ServersCreate, rbac.ServersTags)
	if r := create(tagsOnly); r.Code != 403 || !strings.Contains(string(r.Body), "waiting") {
		t.Fatalf("holding servers.tags but not what the binding gives: %d %s", r.Code, r.Body)
	}
	// renaming a server onto the waiting name is the same act
	renamer := mk("renamer", rbac.ServersView, rbac.ServerSettings)
	if r := w.do("PATCH", "/api/servers/"+w.us1, map[string]any{"name": "Brand New"}, nil, renamer); r.Code != 403 {
		t.Fatalf("rename onto the waiting name: %d %s", r.Code, r.Body)
	}
	if r := create(w.admin); r.Code != 201 {
		t.Fatalf("super admin: %d %s", r.Code, r.Body)
	}
}

// I3: a rename does not move the file's tags (PoC TestPoCRenameRetargetsFileTags) nor its server scopes.
func TestRenameDoesNotRetargetFileEntries(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.newUser("bob", "", rbac.Scope{})
	m, _ := w.hostFile(t, "version: 1\nserverTags:\n  - server: EU One\n    tags: [eu]\n    adopt: true\nbindings:\n  - role: Viewer\n    user: bob\n    scope: {kind: servers, servers: [EU One]}\n")
	settings, _ := w.rbac.CreateRole(nil, "Settings only", []rbac.Perm{rbac.ServersView, rbac.ServerSettings})
	w.newUser("carol", rbac.RoleAdmin, tagScope("eu"))
	u, _ := w.au.UserByName("carol")
	w.rbac.AddBinding(settings.ID, rbac.UserSubject(u.ID), rbac.Scope{Kind: rbac.ScopeServers, Servers: []string{w.us1}})
	carol := w.loginAs("carol", "a-long-enough-pass")
	tagsOf := func(id string) []string { in, _ := w.srv.d.Fleet.Get(id); return in.Config().Tags }
	can := func() bool { return w.rbac.Principal(u.ID, "carol").Can(rbac.PlayersBan, w.us1, tagsOf(w.us1)) }
	if can() {
		t.Fatal("carol may ban on US One before")
	}
	if r := w.do("PATCH", "/api/servers/"+w.eu1, map[string]any{"name": "EU Old"}, nil, carol); r.Code != 200 {
		t.Fatalf("rename 1: %d %s", r.Code, r.Body)
	}
	// carol may not take the pinned name (R2-I2): a Super admin renames, to test that the file still follows its pin
	if r := w.do("PATCH", "/api/servers/"+w.us1, map[string]any{"name": "EU One"}, nil, carol); r.Code != 403 {
		t.Fatalf("rename 2 by carol: %d %s", r.Code, r.Body)
	}
	if r := w.do("PATCH", "/api/servers/"+w.us1, map[string]any{"name": "EU One"}, nil, w.admin); r.Code != 200 {
		t.Fatalf("rename 2: %d %s", r.Code, r.Body)
	}
	st := m.Reload("SIGHUP", nil, false)
	if st.Error != nil {
		t.Fatalf("refused: %s", problemMessages(st.Error.Problems))
	}
	if can() || len(tagsOf(w.us1)) != 1 || tagsOf(w.us1)[0] != "us" {
		t.Fatalf("US One now carries %v", tagsOf(w.us1))
	}
	if got := tagsOf(w.eu1); len(got) != 1 || got[0] != "eu" {
		t.Fatalf("the pinned server lost its tags: %v", got)
	}
	bob := w.rbac.BindingsOf(rbac.UserSubject(w.userID("bob")))
	if len(bob) != 1 || len(bob[0].Scope.Servers) != 1 || bob[0].Scope.Servers[0] != w.eu1 {
		t.Fatalf("bob's scope moved: %+v", bob)
	}
	renamed := false
	for _, wn := range st.Warnings {
		renamed = renamed || wn.Code == "server_renamed"
	}
	if !renamed {
		t.Fatalf("the rename is not reported: %+v", st.Warnings)
	}
	// the host follows the rename in the file: the entry now names the server by its new name
	st = m.Reload("SIGHUP", nil, false)
	if len(st.Warnings) == 0 {
		t.Fatal("the warning vanished although the file is unchanged")
	}
}

// I4: tokens bound to a role that leaves the file lose that binding; the file is applied (PoC TestPoCTokenPinsFileRole).
func TestTokensFollowARoleOutOfTheFile(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.newUser("bob", "", rbac.Scope{})
	m, path := w.hostFile(t, "version: 1\nroles:\n  - name: Helpers\n    permissions: [servers.view, log.view]\n  - name: Keepers\n    permissions: [servers.view]\nbindings:\n  - role: Helpers\n    user: bob\n    scope: {kind: all}\n  - role: Keepers\n    user: bob\n    scope: {kind: all}\n")
	bob := w.loginAs("bob", "a-long-enough-pass")
	roleID := map[string]string{}
	for _, r := range w.rbac.Roles() {
		roleID[r.Name] = r.ID
	}
	mk := func(name string, roles ...string) string {
		var bs []map[string]any
		for _, n := range roles {
			bs = append(bs, map[string]any{"roleId": roleID[n], "scope": map[string]string{"kind": "all"}})
		}
		r := w.do("POST", "/api/tokens", map[string]any{"name": name, "bindings": bs}, nil, bob)
		if r.Code != 201 {
			t.Fatalf("token %s: %d %s", name, r.Code, r.Body)
		}
		var b struct{ Info struct{ ID string } }
		json.Unmarshal(r.Body, &b)
		return b.Info.ID
	}
	only := mk("pin", "Helpers")
	both := mk("two", "Helpers", "Keepers")
	// the host revokes bob: drops the role Helpers and his bindings
	os.WriteFile(path, []byte("version: 1\nroles:\n  - name: Keepers\n    permissions: [servers.view]\nbindings:\n  - role: Keepers\n    user: bob\n    scope: {kind: all}\n"), 0o600)
	st := m.Reload("SIGHUP", nil, false)
	if st.Error != nil {
		t.Fatalf("refused: %s", problemMessages(st.Error.Problems))
	}
	for _, b := range w.rbac.Bindings() {
		if b.RoleID == roleID["Helpers"] {
			t.Fatalf("a binding of Helpers is left: %+v", b)
		}
	}
	if tk, _, _ := w.au.TokenByID(only); tk.RevokedAt.IsZero() {
		t.Fatalf("the token without bindings is live")
	}
	if tk, _, _ := w.au.TokenByID(both); !tk.RevokedAt.IsZero() {
		t.Fatalf("the token with a binding left was revoked")
	}
	if len(w.rbac.BindingsOf(rbac.TokenSubject(both))) != 1 {
		t.Fatal("the other binding of the token went")
	}
	named := false
	for _, wn := range st.Warnings {
		named = named || (wn.Code == "token_bindings_removed" && strings.Contains(wn.Message, "pin") && strings.Contains(wn.Message, "two"))
	}
	if !named {
		t.Fatalf("the message does not name the tokens: %+v", st.Warnings)
	}
	rows := 0
	for _, e := range one(w.audit.List(audit.Filter{Limit: 500})) {
		if e.Action == audit.BindingRemove && e.Target == rbac.TokenSubject(only) {
			rows++
		}
	}
	if rows != 1 {
		t.Fatalf("%d audit rows for the removed token binding", rows)
	}
}

// C2: a file with a problem elsewhere is refused as a whole, but the name it waits for stays held: the host fixes the
// typo and the retry would attach the binding.
func TestWaitingBindingHoldsWhileTheFileIsRefused(t *testing.T) {
	t.Parallel()
	role := func(w *world) string {
		r, _ := w.rbac.CreateRole(nil, "Account manager", []rbac.Perm{rbac.UsersManage})
		return w.newUser("umgr", r.ID, rbac.AllScope)
	}
	create := func(w *world, c string) resp {
		return w.do("POST", "/api/users", map[string]any{"username": "alice"}, nil, c)
	}
	t.Run("a typo elsewhere", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t)
		path := filepath.Join(t.TempDir(), "commander.yaml")
		os.WriteFile(path, []byte("version: 1\nbindings:\n  - role: Super admin\n    user: alice\n    scope: {kind: all}\nroles:\n  - name: Typo\n    permissions: [servers.fly]\n"), 0o600)
		m := w.srv.d.Config
		m.FlagPath = path
		if st := m.Reload("start", nil, false); st.Error == nil {
			t.Fatal("the file was not refused")
		}
		if r := create(w, role(w)); r.Code != 403 || !strings.Contains(string(r.Body), "waiting_binding") {
			t.Fatalf("create: %d %s", r.Code, r.Body)
		}
	})
	t.Run("a role the file does not define", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t)
		path := filepath.Join(t.TempDir(), "commander.yaml")
		os.WriteFile(path, []byte("version: 1\nbindings:\n  - role: Defined Later\n    user: alice\n    scope: {kind: all}\n"), 0o600)
		m := w.srv.d.Config
		m.FlagPath = path
		m.Reload("start", nil, false)
		if r := create(w, role(w)); r.Code != 403 {
			t.Fatalf("create: %d %s", r.Code, r.Body)
		}
	})
	t.Run("the file is no longer YAML", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t)
		m, path := w.hostFile(t, ghostSuperAdmin)
		os.WriteFile(path, []byte("version: 1\nbindings: [\n"), 0o600)
		if st := m.Reload("SIGHUP", nil, false); st.Error == nil {
			t.Fatal("the file was not refused")
		}
		um := role(w)
		if r := w.do("POST", "/api/users", map[string]any{"username": "ghost"}, nil, um); r.Code != 403 {
			t.Fatalf("create: %d %s", r.Code, r.Body)
		}
	})
}
