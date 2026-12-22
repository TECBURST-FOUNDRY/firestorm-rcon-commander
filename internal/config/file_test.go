// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package config

import (
	"fmt"
	"strings"
	"testing"
)

func probs(t *testing.T, src string) []Problem {
	t.Helper()
	_, ps := Parse([]byte(src))
	return ps
}

// has asserts a problem with this code at this line and column.
func has(t *testing.T, ps []Problem, code string, line, col int) Problem {
	t.Helper()
	for _, p := range ps {
		if p.Code == code && p.Line == line && p.Column == col {
			return p
		}
	}
	t.Fatalf("no %s problem at %d:%d in %v", code, line, col, ps)
	return Problem{}
}

const goodFile = `version: 1
settings:
  localLogin: true
  identifierRetentionDays: 90
roles:
  - name: Event moderator
    permissions: [servers.view, players.kick]
    requireTwoFactor: true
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
    clientSecretFile: /run/secrets/keycloak
serverTags:
  - server: eu1
    tags: [eu, ranked]
`

func TestParseAcceptsTheExample(t *testing.T) {
	t.Parallel()
	f, ps := Parse([]byte(goodFile))
	if len(ps) != 0 {
		t.Fatalf("problems: %v", ps)
	}
	if f.Version != 1 || len(f.Roles) != 1 || f.Roles[0].Permissions[1] != "players.kick" || !f.Roles[0].RequireTwoFactor {
		t.Fatalf("%+v", f)
	}
	if f.Settings == nil || f.Settings.IdentifierRetentionDays == nil || *f.Settings.IdentifierRetentionDays != 90 {
		t.Fatalf("settings %+v", f.Settings)
	}
	if f.Bindings[0].Scope.Tags[0] != "eu" || f.Providers[0].ClientSecretFile != "/run/secrets/keycloak" {
		t.Fatalf("%+v", f)
	}
}

func TestParseErrorsAreLinePrecise(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, src, code string
		line, col       int
	}{
		{"unknown permission", "version: 1\nroles:\n  - name: R\n    permissions: [servers.view, servers.fly]\n", "unknown_permission", 4, 33},
		{"unknown field", "version: 1\nroles:\n  - name: R\n    permisions: []\n", "unknown_field", 4, 5},
		{"wrong type", "version: 1\nsettings:\n  localLogin: maybe\n", "type", 3, 15},
		{"missing version", "roles: []\n", "version", 1, 1},
		{"future version", "version: 2\n", "version", 1, 10},
		{"inline secret", "version: 1\nproviders:\n  - id: kc\n    kind: oidc\n    name: KC\n    issuer: https://a.example\n    clientId: c\n    clientSecret: hunter2\n", "inline_secret", 8, 19},
		{"duplicate key", "version: 1\nversion: 1\n", "duplicate_key", 2, 1},
		{"retention negative", "version: 1\nsettings:\n  identifierRetentionDays: -3\n", "range", 3, 28},
		{"two subjects", "version: 1\nbindings:\n  - role: Viewer\n    user: a\n    group: kc:x\n    scope: {kind: all}\n", "subject", 3, 5},
		{"servers scope without servers", "version: 1\nbindings:\n  - role: Viewer\n    user: a\n    scope: {kind: servers}\n", "scope", 5, 12},
		{"built-in role name", "version: 1\nroles:\n  - name: Viewer\n    permissions: []\n", "builtin_role", 3, 11},
		{"anchor", "version: 1\nroles:\n  - &a\n    name: R\n", "yaml", 3, 5},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			has(t, probs(t, c.src), c.code, c.line, c.col)
		})
	}
}

func TestParseSyntaxErrorHasALine(t *testing.T) {
	t.Parallel()
	ps := probs(t, "version: 1\nroles:\n  - name: [unclosed\n")
	if len(ps) == 0 || ps[0].Line == 0 || ps[0].Code != "yaml" {
		t.Fatalf("%v", ps)
	}
}

func TestInlineSecretIsRefusedWithAClearMessage(t *testing.T) {
	t.Parallel()
	ps := probs(t, "version: 1\nproviders:\n  - id: kc\n    kind: oidc\n    name: KC\n    issuer: https://a.example\n    clientId: c\n    clientSecret: hunter2\n")
	p := has(t, ps, "inline_secret", 8, 19)
	if !strings.Contains(p.Message, "clientSecretFile") || !strings.Contains(p.Message, "${") || strings.Contains(p.Message, "hunter2") {
		t.Fatalf("message %q", p.Message)
	}
	// an environment reference is fine
	ok := probs(t, "version: 1\nproviders:\n  - id: kc\n    kind: oidc\n    name: KC\n    issuer: https://a.example\n    clientId: c\n    clientSecret: ${KC_SECRET}\n")
	if len(ok) != 0 {
		t.Fatalf("%v", ok)
	}
}

func TestProblemString(t *testing.T) {
	t.Parallel()
	p := Problem{Line: 4, Column: 7, Message: "bad"}
	if got := p.String("c.yaml"); got != "c.yaml:4:7: bad" {
		t.Fatal(got)
	}
	_ = fmt.Sprint
}
