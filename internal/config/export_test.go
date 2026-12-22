// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/idp"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
)

// uiSetup makes a UI-owned setup: role, bindings of every subject kind, a provider, tags.
func (e *env) uiSetup() {
	e.t.Helper()
	alice := e.user("alice")
	e.server("eu1", "eu", "ranked")
	e.server("us1")
	role, err := e.rb.CreateRole(nil, "Event mod", []rbac.Perm{rbac.ServersView, rbac.PlayersKick})
	if err != nil {
		e.t.Fatal(err)
	}
	e.rb.SetRequireTwoFactor(nil, role.ID, true)
	name := "Keycloak"
	if _, err := e.ip.Create(idp.Input{ID: "keycloak", Kind: "oidc", Name: &name, ClientSecret: "s3cr3t", Issuer: ptr("https://sso.example.org/realms/main"), ClientID: ptr("commander"),
		GroupClaim: ptr("roles"), EmailDomains: &[]string{"example.org"}}); err != nil {
		e.t.Fatal(err)
	}
	dn := "Discord"
	if _, err := e.ip.Create(idp.Input{Kind: "discord", Name: &dn, ClientSecret: "d", GuildID: ptr("123456789012345678"), ClientID: ptr("dc")}); err != nil {
		e.t.Fatal(err)
	}
	add := func(role, subject string, sc rbac.Scope) {
		if _, err := e.rb.AddBinding(role, subject, sc); err != nil {
			e.t.Fatal(err)
		}
	}
	add(role.ID, rbac.UserSubject(alice.ID), rbac.Scope{Kind: "tags", Tags: []string{"eu"}})
	add(rbac.RoleViewer, rbac.GroupSubject("keycloak", "mods"), rbac.AllScope)
	add(rbac.RoleModerator, rbac.DiscordSubject("123456789012345678", "987654321"), rbac.Scope{Kind: "servers", Servers: []string{"us1"}})
}

func (e *env) placeholders(src string) {
	e.t.Helper()
	for _, line := range strings.Split(src, "\n") {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(line), "clientSecretFile: "); ok {
			p := filepath.Join(e.dir, rest)
			os.MkdirAll(filepath.Dir(p), 0o700)
			if err := os.WriteFile(p, []byte("restored-secret\n"), 0o600); err != nil {
				e.t.Fatal(err)
			}
		}
	}
}

func TestExportRoundTrip(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.uiSetup()
	src, err := e.eng.Export()
	if err != nil {
		t.Fatal(err)
	}
	text := string(src)
	for _, secret := range []string{"s3cr3t", `"d"`} {
		if strings.Contains(text, secret) {
			t.Fatalf("a secret is in the export:\n%s", text)
		}
	}
	if !strings.Contains(text, "clientSecretFile: secrets/keycloak.secret") || !strings.Contains(text, "adopt: true") {
		t.Fatalf("export:\n%s", text)
	}

	// it parses without a problem against the schema rules and applies cleanly to the install it came from
	f, ps := Parse(src)
	if len(ps) != 0 {
		t.Fatalf("the export does not parse: %v\n%s", ps, text)
	}
	if len(f.Roles) != 1 || len(f.Bindings) != 4 || len(f.Providers) != 2 || len(f.ServerTags) != 1 {
		t.Fatalf("content: %d roles %d bindings %d providers %d serverTags\n%s", len(f.Roles), len(f.Bindings), len(f.Providers), len(f.ServerTags), text)
	}
	e.placeholders(text)
	res, ps := e.eng.Run(f, e.dir, nil, true)
	if len(ps) != 0 {
		t.Fatalf("re-import: %v\n%s", ps, text)
	}
	if len(res.Pending) != 0 {
		t.Fatalf("pending %+v", res.Pending)
	}
	// everything is now owned by the file, so nothing is left to export, and the same file is a no-op
	again, _ := e.eng.Export()
	g, _ := Parse(again)
	if len(g.Roles)+len(g.Bindings)+len(g.Providers)+len(g.ServerTags) != 0 {
		t.Fatalf("UI objects left after adopting everything:\n%s", again)
	}
	if res, ps := e.eng.Run(f, e.dir, nil, true); len(ps) != 0 || len(res.Changes) != 0 {
		t.Fatalf("second import: %v %+v", ps, res.Changes)
	}

	// and into a fresh install that has the same users and servers
	e2 := newEnv(t)
	e2.user("alice")
	e2.server("eu1")
	e2.server("us1")
	e2.placeholders(text)
	if _, ps := e2.eng.Run(f, e2.dir, nil, true); len(ps) != 0 {
		t.Fatalf("fresh install: %v", ps)
	}
	if p, _ := e2.ip.Get("keycloak"); !p.Managed || p.Config.GroupClaim != "roles" || len(p.Config.EmailDomains) != 1 {
		t.Fatalf("provider %+v", p)
	}
}

func TestExportIgnoresWhatTheFileOwns(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.mustRun("version: 1\nroles:\n  - name: From file\n    permissions: [servers.view]\n")
	src, _ := e.eng.Export()
	f, _ := Parse(src)
	if len(f.Roles) != 0 {
		t.Fatalf("a config role was exported:\n%s", src)
	}
}
