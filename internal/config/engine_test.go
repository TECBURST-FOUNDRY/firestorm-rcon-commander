// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/audit"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/history"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/idp"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
)

func fullFile(secretPath string) string {
	return fmt.Sprintf(`version: 1
settings:
  identifierRetentionDays: 30
roles:
  - name: Event moderator
    permissions: [servers.view, players.kick]
bindings:
  - role: Event moderator
    user: alice
    scope: {kind: tags, tags: [eu]}
  - role: Viewer
    group: keycloak:mods
    scope: {kind: all}
providers:
  - id: keycloak
    kind: oidc
    name: Keycloak
    enabled: true
    issuer: https://sso.example.org/realms/main
    clientId: commander
    clientSecretFile: %s
serverTags:
  - server: eu1
    tags: [eu]
`, secretPath)
}

func TestApplyCreatesWhatTheFileDefinesAndAuditsEachChange(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	alice := e.user("alice")
	eu1 := e.server("eu1")
	res := e.mustRun(fullFile(e.secretFile("topsecret")))

	// role, bindings, provider, tags and the setting exist and are owned by the file
	var role rbac.Role
	for _, r := range e.rb.Roles() {
		if r.Name == "Event moderator" {
			role = r
		}
	}
	if role.ID == "" || !role.Managed || len(role.Perms) != 2 {
		t.Fatalf("role %+v", role)
	}
	bs := e.rb.BindingsOf(rbac.UserSubject(alice.ID))
	if len(bs) != 1 || !bs[0].Managed || bs[0].RoleID != role.ID || bs[0].Scope.Kind != "tags" || bs[0].Scope.Tags[0] != "eu" {
		t.Fatalf("alice %+v", bs)
	}
	if g := e.rb.BindingsOf(rbac.GroupSubject("keycloak", "mods")); len(g) != 1 || !g[0].Managed || g[0].RoleID != rbac.RoleViewer {
		t.Fatalf("group %+v", g)
	}
	p, ok := e.ip.Get("keycloak")
	if !ok || !p.Managed || !p.Enabled || p.Config.ClientID != "commander" || !e.ip.SecretEquals("keycloak", "topsecret") {
		t.Fatalf("provider %+v", p)
	}
	if !e.fl.TagsManaged(eu1) {
		t.Fatal("tags not managed")
	}
	in, _ := e.fl.Get(eu1)
	if tags := in.Config().Tags; len(tags) != 1 || tags[0] != "eu" {
		t.Fatalf("tags %v", tags)
	}
	if e.st.Setting(history.RetentionSetting) != "30" {
		t.Fatalf("retention %q", e.st.Setting(history.RetentionSetting))
	}

	// one audit row per change, by "config file", none naming a server or tag in a global row
	rows := e.auditBy(audit.ConfigActor)
	if len(rows) != len(res.Changes) || len(rows) < 6 {
		t.Fatalf("%d audit rows for %d changes: %+v", len(rows), len(res.Changes), rows)
	}
	for _, r := range rows {
		if r.ServerID == "" && (strings.Contains(r.Detail, "eu") && r.Action == audit.BindingAdd) {
			t.Fatalf("a global row names a tag: %+v", r)
		}
	}

	// applying the same file again changes nothing, ends no session and writes no row
	before := len(e.auditRows())
	res = e.mustRun(fullFile(e.secretFile("topsecret")))
	if len(res.Changes) != 0 || len(e.auditRows()) != before {
		t.Fatalf("second run: %+v, %d rows", res.Changes, len(e.auditRows())-before)
	}
}

func TestUnknownUserWaitsAndIsReported(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	src := "version: 1\nbindings:\n  - role: Viewer\n    user: nobody\n    scope: {kind: all}\n"
	res := e.mustRun(src)
	if len(res.Pending) != 1 || res.Pending[0].Name != "nobody" || res.Pending[0].Line != 4 {
		t.Fatalf("pending %+v", res.Pending)
	}
	if len(e.rb.Bindings()) != 1 { // only the admin's
		t.Fatalf("a binding for an unknown user was written: %+v", e.rb.Bindings())
	}
	u := e.user("nobody")
	res = e.mustRun(src)
	if len(res.Pending) != 0 || len(e.rb.BindingsOf(rbac.UserSubject(u.ID))) != 1 {
		t.Fatalf("after the user exists: %+v", res)
	}
}

func TestSuperAdminNeverThroughAGroup(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	cases := map[string]string{
		"super admin to a group": "version: 1\nproviders:\n  - id: kc\n    kind: oidc\n    name: KC\n    issuer: https://a.example\n    clientId: c\n    clientSecretFile: %s\nbindings:\n  - role: Super admin\n    group: kc:root\n    scope: {kind: all}\n",
		"every permission":       "version: 1\nproviders:\n  - id: kc\n    kind: oidc\n    name: KC\n    issuer: https://a.example\n    clientId: c\n    clientSecretFile: %s\nroles:\n  - name: Almost\n    permissions: [" + allPerms() + "]\nbindings:\n  - role: Almost\n    group: kc:root\n    scope: {kind: all}\n",
	}
	for name, tpl := range cases {
		src := fmt.Sprintf(tpl, e.secretFile("s"))
		_, ps := e.run(src)
		var found bool
		for _, p := range ps {
			found = found || (p.Code == "group_super_admin" && p.Line > 8)
		}
		if !found {
			t.Fatalf("%s: %v", name, ps)
		}
	}
	if len(e.rb.GroupBindings([]string{rbac.GroupSubject("kc", "root")})) != 0 {
		t.Fatal("a group binding was written")
	}
}

func allPerms() string {
	var s []string
	for _, i := range rbac.Catalogue {
		s = append(s, string(i.Perm))
	}
	return strings.Join(s, ", ")
}

func TestLockoutIsRefusedAndTheLastGoodStateKept(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.dropAdminSuperAdmin()
	bob := e.user("bob")
	good := "version: 1\nbindings:\n  - role: Super admin\n    user: bob\n    scope: {kind: all}\n"
	e.mustRun(good)
	if e.rb.SuperAdmins() != 1 {
		t.Fatal("bob is not the Super admin")
	}
	// the file now drops bob's binding: nobody who can log in would be a Super admin
	_, ps := e.run("version: 1\nroles:\n  - name: Harmless\n    permissions: [servers.view]\n")
	if problemCodes(ps) != "lockout" {
		t.Fatalf("%v", ps)
	}
	if e.rb.SuperAdmins() != 1 || len(e.rb.BindingsOf(rbac.UserSubject(bob.ID))) != 1 {
		t.Fatal("the refused file changed something")
	}
	for _, r := range e.rb.Roles() {
		if r.Name == "Harmless" {
			t.Fatal("the role of the refused file was written")
		}
	}
	// turning local login off would lock out a Super admin who is not the break-glass account
	_, ps = e.run(good + "settings:\n  localLogin: false\n")
	if problemCodes(ps) != "lockout" {
		t.Fatalf("local login: %v", ps)
	}
}

func TestOwnershipConflictNamesTheObjectAndAdoptTransfersIt(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.user("alice")
	ui, err := e.rb.CreateRole(nil, "Helpers", []rbac.Perm{rbac.ServersView})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.rb.AddBinding(ui.ID, rbac.UserSubject(u.ID), rbac.AllScope); err != nil {
		t.Fatal(err)
	}
	src := "version: 1\nroles:\n  - name: helpers\n    permissions: [servers.view, log.view]\n"
	_, ps := e.run(src)
	if len(ps) != 1 || ps[0].Code != "role_conflict" || ps[0].Line != 3 || !strings.Contains(ps[0].Message, "helpers") ||
		!strings.Contains(ps[0].Hint, "adopt: true") {
		t.Fatalf("%+v", ps)
	}
	if r, _ := e.rb.Role(ui.ID); r.Managed || len(r.Perms) != 1 {
		t.Fatal("the UI role was touched")
	}
	e.mustRun(src + "    adopt: true\n")
	r, _ := e.rb.Role(ui.ID)
	if !r.Managed || len(r.Perms) != 2 || r.ID != ui.ID {
		t.Fatalf("after adopt: %+v", r)
	}
	if len(e.rb.BindingsOf(rbac.UserSubject(u.ID))) != 1 { // the UI binding to it is still there
		t.Fatal("the UI binding was removed")
	}
}

func TestIdenticalUIBindingNeedsAdopt(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.user("alice")
	if _, err := e.rb.AddBinding(rbac.RoleViewer, rbac.UserSubject(u.ID), rbac.AllScope); err != nil {
		t.Fatal(err)
	}
	src := "version: 1\nbindings:\n  - role: Viewer\n    user: alice\n    scope: {kind: all}\n"
	_, ps := e.run(src)
	if problemCodes(ps) != "binding_conflict" {
		t.Fatalf("%v", ps)
	}
	e.mustRun(src + "    adopt: true\n")
	bs := e.rb.BindingsOf(rbac.UserSubject(u.ID))
	if len(bs) != 1 || !bs[0].Managed {
		t.Fatalf("%+v", bs)
	}
}

func TestRemovalNeverTouchesUIObjects(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	alice := e.user("alice")
	srvFile := e.server("eu1")
	srvUI := e.server("us1", "ui-tag")
	e.mustRun(fullFile(e.secretFile("topsecret")))
	// objects the UI owns
	uiRole, _ := e.rb.CreateRole(nil, "UI role", []rbac.Perm{rbac.ServersView})
	uiBind, _ := e.rb.AddBinding(uiRole.ID, rbac.UserSubject(alice.ID), rbac.Scope{Kind: "servers", Servers: []string{srvUI}})
	name, secret := "UI provider", "s"
	if _, err := e.ip.Create(idp.Input{ID: "uiprov", Kind: "oidc", Name: &name, ClientSecret: secret, Issuer: ptr("https://ui.example"), ClientID: ptr("c")}); err != nil {
		t.Fatal(err)
	}

	res := e.mustRun("version: 1\n") // the file now defines nothing

	if len(res.Changes) < 5 {
		t.Fatalf("changes %+v", res.Changes)
	}
	for _, r := range e.rb.Roles() {
		if r.Managed {
			t.Fatalf("a config role is left: %+v", r)
		}
	}
	if _, ok := e.rb.Role(uiRole.ID); !ok {
		t.Fatal("UI role removed")
	}
	if _, ok := e.rb.Binding(uiBind.ID); !ok {
		t.Fatal("UI binding removed")
	}
	if _, ok := e.ip.Get("keycloak"); ok {
		t.Fatal("config provider is left")
	}
	if p, ok := e.ip.Get("uiprov"); !ok || p.Managed {
		t.Fatal("UI provider touched")
	}
	if e.fl.TagsManaged(srvFile) {
		t.Fatal("tags still managed")
	}
	in, _ := e.fl.Get(srvFile)
	if len(in.Config().Tags) != 0 {
		t.Fatalf("file tags not released: %v", in.Config().Tags)
	}
	in, _ = e.fl.Get(srvUI)
	if tags := in.Config().Tags; len(tags) != 1 || tags[0] != "ui-tag" {
		t.Fatalf("UI tags touched: %v", tags)
	}
	if e.ip.Retired("keycloak") == false {
		t.Fatal("the removed provider id must stay retired")
	}
}

func ptr(s string) *string { return &s }

func TestSessionsEndWhenTheFileRemovesAccess(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.user("alice")
	e.mustRun("version: 1\nbindings:\n  - role: Viewer\n    user: alice\n    scope: {kind: all}\n")
	tok, _, err := e.au.Login("10.0.0.1", "alice", "a-long-enough-pass")
	if err != nil || !e.au.Valid(tok) {
		t.Fatalf("login: %v", err)
	}
	e.mustRun("version: 1\n") // the binding leaves the file
	if e.au.Valid(tok) {
		t.Fatal("the session survived the removal of the user's access")
	}

	// an unchanged file leaves sessions alone
	e.mustRun("version: 1\nbindings:\n  - role: Viewer\n    user: alice\n    scope: {kind: all}\n")
	tok, _, _ = e.au.Login("10.0.0.1", "alice", "a-long-enough-pass")
	e.mustRun("version: 1\nbindings:\n  - role: Viewer\n    user: alice\n    scope: {kind: all}\n")
	if !e.au.Valid(tok) {
		t.Fatal("a reload without a change ended a session")
	}
}

func TestTagChangeByTheFileEndsTagScopedSessions(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.user("alice")
	e.server("eu1")
	e.mustRun("version: 1\nserverTags:\n  - server: eu1\n    tags: [eu]\nbindings:\n  - role: Viewer\n    user: alice\n    scope: {kind: tags, tags: [eu]}\n")
	tok, _, _ := e.au.Login("10.0.0.1", "alice", "a-long-enough-pass")
	e.mustRun("version: 1\nserverTags:\n  - server: eu1\n    tags: [eu, other]\nbindings:\n  - role: Viewer\n    user: alice\n    scope: {kind: tags, tags: [eu]}\n")
	if e.au.Valid(tok) || e.tagsChanged == 0 {
		t.Fatal("a tag change by the file did not end the sessions that depend on tags")
	}
}

func TestReferencesMustExist(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.user("alice")
	e.server("eu1")
	cases := map[string]struct{ src, code string }{
		"role":     {"version: 1\nbindings:\n  - role: Ghost\n    user: alice\n    scope: {kind: all}\n", "unknown_role"},
		"provider": {"version: 1\nbindings:\n  - role: Viewer\n    group: nope:mods\n    scope: {kind: all}\n", "unknown_provider"},
		"server":   {"version: 1\nbindings:\n  - role: Viewer\n    user: alice\n    scope: {kind: servers, servers: [mars]}\n", "unknown_server"},
		"tag":      {"version: 1\nbindings:\n  - role: Viewer\n    user: alice\n    scope: {kind: tags, tags: [nowhere]}\n", "unknown_tag"},
		"discord":  {"version: 1\nbindings:\n  - role: Viewer\n    discordRole: \"12345678\"\n    scope: {kind: all}\n", "unknown_provider"},
	}
	for name, c := range cases {
		_, ps := e.run(c.src)
		if problemCodes(ps) != c.code || ps[0].Line == 0 {
			t.Fatalf("%s: %v", name, ps)
		}
	}
}

func TestSecretReferencesAreResolvedAndMustWork(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	tpl := "version: 1\nproviders:\n  - id: kc\n    kind: oidc\n    name: KC\n    issuer: https://a.example\n    clientId: c\n    %s\n"
	_, ps := e.run(fmt.Sprintf(tpl, "clientSecretFile: /nonexistent/secret"))
	if len(ps) != 1 || ps[0].Code != "secret_file" || ps[0].Line != 8 {
		t.Fatalf("%v", ps)
	}
	_, ps = e.run(fmt.Sprintf(tpl, "clientSecret: ${NOT_SET}"))
	if len(ps) != 1 || ps[0].Code != "secret_env" {
		t.Fatalf("%v", ps)
	}
	e.mustRun(fmt.Sprintf(tpl, "clientSecret: ${KC_SECRET}"))
	if !e.ip.SecretEquals("kc", "env-secret") {
		t.Fatal("the environment secret was not stored")
	}
	// the secret is encrypted at rest and never in the audit log
	var raw string
	e.st.DB.QueryRow(`SELECT secret_enc FROM providers WHERE id='kc'`).Scan(&raw)
	if strings.Contains(raw, "env-secret") {
		t.Fatal("secret stored in clear")
	}
	for _, r := range e.auditRows() {
		if strings.Contains(r.Target+r.Detail, "env-secret") {
			t.Fatalf("secret in the audit log: %+v", r)
		}
	}
}

func TestRoleLeavingTheFileWhileUIBindingsUseItIsRefused(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.user("alice")
	e.mustRun("version: 1\nroles:\n  - name: Temp\n    permissions: [servers.view]\n")
	var id string
	for _, r := range e.rb.Roles() {
		if r.Name == "Temp" {
			id = r.ID
		}
	}
	if _, err := e.rb.AddBinding(id, rbac.UserSubject(u.ID), rbac.AllScope); err != nil {
		t.Fatal(err)
	}
	_, ps := e.run("version: 1\n")
	if problemCodes(ps) != "role_in_use" || !strings.Contains(ps[0].Message, "Temp") {
		t.Fatalf("%v", ps)
	}
	if _, ok := e.rb.Role(id); !ok {
		t.Fatal("the role was deleted")
	}
}

// uploader is an account with auth.manage and rbac.manage that is not a Super admin.
func (e *env) uploader(name string, perms ...rbac.Perm) *rbac.Principal {
	e.t.Helper()
	u := e.user(name)
	role, err := e.rb.CreateRole(nil, "Role of "+name, perms)
	if err != nil {
		e.t.Fatal(err)
	}
	if _, err := e.rb.AddBinding(role.ID, rbac.UserSubject(u.ID), rbac.AllScope); err != nil {
		e.t.Fatal(err)
	}
	return e.rb.Principal(u.ID, name)
}

func (e *env) runAs(actor *rbac.Principal, src string) []Problem {
	e.t.Helper()
	f, ps := Parse([]byte(src))
	if len(ps) > 0 {
		e.t.Fatalf("parse: %v", ps)
	}
	_, ps = e.eng.Run(f, e.dir, actor, true)
	return ps
}

func TestUploadedFileCannotGrantMoreThanTheUploaderHolds(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	actor := e.uploader("mgr", rbac.AuthManage, rbac.RBACManage)
	e.user("alice")
	ps := e.runAs(actor, "version: 1\nbindings:\n  - role: Super admin\n    user: alice\n    scope: {kind: all}\n")
	if problemCodes(ps) != "forbidden_grant" || ps[0].Line != 3 {
		t.Fatalf("%v", ps)
	}
	ps = e.runAs(actor, "version: 1\nroles:\n  - name: Wide\n    permissions: [players.kick]\n")
	if problemCodes(ps) != "forbidden_grant" {
		t.Fatalf("a role with permissions the uploader lacks: %v", ps)
	}
	// the host (no actor) may
	e.mustRun("version: 1\nbindings:\n  - role: Super admin\n    user: alice\n    scope: {kind: all}\n")
}

func TestUploadOfRolesAndBindingsNeedsRBACManage(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	actor := e.uploader("authonly", rbac.AuthManage, rbac.ServersView)
	ps := e.runAs(actor, "version: 1\nroles:\n  - name: Mine\n    permissions: [servers.view]\n")
	if problemCodes(ps) != "forbidden_grant" || !strings.Contains(ps[0].Message, "rbac.manage") {
		t.Fatalf("%v", ps)
	}
	// settings need only auth.manage
	if ps := e.runAs(actor, "version: 1\nsettings:\n  identifierRetentionDays: 9\n"); len(ps) != 0 {
		t.Fatalf("%v", ps)
	}
}

func TestUploadMayNotChangeTheAccessOfAStrongerAccount(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	actor := e.uploader("mgr", rbac.AuthManage, rbac.RBACManage, rbac.ServersView, rbac.LogView, rbac.HistoryView, rbac.BansView)
	root := e.user("root")
	e.rb.AddBinding(rbac.RoleSuperAdmin, rbac.UserSubject(root.ID), rbac.AllScope)
	// a harmless role for a Super admin: the uploader could force a second factor or strip it, so the account is out of reach
	ps := e.runAs(actor, "version: 1\nbindings:\n  - role: Viewer\n    user: root\n    scope: {kind: all}\n")
	if problemCodes(ps) != "forbidden_grant" || !strings.Contains(ps[0].Message, "account that holds more") {
		t.Fatalf("%v", ps)
	}
}

func TestUploadedSecretFilesStayInsideTheSecretsDirectory(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	actor := e.uploader("mgr", rbac.AuthManage, rbac.RBACManage)
	tpl := "version: 1\nproviders:\n  - id: kc\n    kind: oidc\n    name: KC\n    issuer: https://a.example\n    clientId: c\n    clientSecretFile: %s\n"
	os.MkdirAll(filepath.Join(e.dir, "secrets"), 0o700)
	os.WriteFile(filepath.Join(e.dir, "secrets", "kc.secret"), []byte("ok\n"), 0o600)
	os.WriteFile(filepath.Join(e.dir, "mfa-secret-key"), []byte("key"), 0o600)
	os.Symlink(filepath.Join(e.dir, "mfa-secret-key"), filepath.Join(e.dir, "secrets", "link"))
	for _, bad := range []string{"mfa-secret-key", "../mfa-secret-key", filepath.Join(e.dir, "mfa-secret-key"), "secrets/link", "secrets/../mfa-secret-key", "/etc/passwd", "/dev/zero", "secrets"} {
		ps := e.runAs(actor, fmt.Sprintf(tpl, bad))
		// any name but secrets/<id>.secret is refused by name (secret_file_provider), before the disk is looked at
		if len(ps) != 1 || ps[0].Code != "secret_file_provider" || ps[0].Line != 8 {
			t.Errorf("%s: %v", bad, ps)
		}
	}
	if ps := e.runAs(actor, fmt.Sprintf(tpl, "secrets/kc.secret")); len(ps) != 0 {
		t.Fatalf("the secrets directory: %v", ps)
	}
	if !e.ip.SecretEquals("kc", "ok") {
		t.Fatal("secret not stored")
	}
	// an environment reference reads the process environment: refused in an upload
	ps := e.runAs(actor, "version: 1\nproviders:\n  - id: kc2\n    kind: oidc\n    name: KC2\n    issuer: https://a.example\n    clientId: c\n    clientSecret: ${KC_SECRET}\n")
	if len(ps) != 1 || ps[0].Code != "secret_env_upload" {
		t.Fatalf("%v", ps)
	}
}

func TestSecretFilesAreReadThroughALimit(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	big := filepath.Join(e.dir, "big")
	os.WriteFile(big, []byte(strings.Repeat("x", 100000)), 0o600)
	for _, f := range []string{"/dev/zero", big, e.dir} {
		_, ps := e.run(fmt.Sprintf("version: 1\nproviders:\n  - id: kc\n    kind: oidc\n    name: KC\n    issuer: https://a.example\n    clientId: c\n    clientSecretFile: %s\n", f))
		if len(ps) != 1 || (ps[0].Code != "secret_file" && ps[0].Code != "secret_length") {
			t.Errorf("%s: %v", f, ps)
		}
	}
}

func TestDryRunWritesNothing(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.user("alice")
	f, _ := Parse([]byte(fullFile(e.secretFile("x"))))
	res, ps := e.eng.Run(f, e.dir, nil, false)
	if len(ps) != 0 || len(res.Changes) == 0 {
		t.Fatalf("%v %+v", ps, res)
	}
	if _, ok := e.ip.Get("keycloak"); ok || len(e.auditBy(audit.ConfigActor)) != 0 {
		t.Fatal("a dry run wrote")
	}
}
