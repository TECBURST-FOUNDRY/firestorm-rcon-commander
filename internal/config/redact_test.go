// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package config

import (
	"strings"
	"testing"
)

const redactHead = "version: 1\nproviders:\n  - id: kc\n    kind: oidc\n    name: K\n    issuer: https://sso.example.org\n    clientId: c\n"

// R2-m1: every form of an inline client secret is replaced, each in a file that is refused (PoC TestPoC2RedactedLeaks).
func TestRedactReplacesEveryFormOfAnInlineSecret(t *testing.T) {
	t.Parallel()
	const secret = "hunter2secret"
	cases := []struct{ name, body string }{
		{"plain", redactHead + "    clientSecret: hunter2secret\n"},
		{"flow mapping on the providers line", "version: 1\nproviders: [{id: kc, kind: oidc, name: K, issuer: https://sso.example.org, clientId: c, clientSecret: hunter2secret}]\n"},
		{"one-line JSON", `{"version": 1, "providers": [{"id": "kc", "kind": "oidc", "name": "K", "issuer": "https://sso.example.org", "clientId": "c", "clientSecret": "hunter2secret"}]}` + "\n"},
		{"flow mapping, clientSecret first key", "version: 1\nproviders:\n  - {clientSecret: hunter2secret, id: kc, kind: oidc, name: K, issuer: https://sso.example.org, clientId: c}\n"},
		{"value on the next line", redactHead + "    clientSecret:\n      hunter2secret\n"},
		{"comma in a block plain scalar", redactHead + "    clientSecret: abcd,hunter2secret\n"},
		{"hash without space", redactHead + "    clientSecret: abcd#hunter2secret\n"},
		{"bracket in a plain scalar", redactHead + "    clientSecret: abcd]hunter2secret\n"},
		{"doubled single quote", redactHead + "    clientSecret: 'ab''hunter2secret'\n"},
		{"double quoted over two lines", redactHead + "    clientSecret: \"abcd\n      hunter2secret\"\n"},
		{"quoted key, block scalar one column deeper", "version: 1\nproviders:\n  - id: kc\n    kind: oidc\n    name: K\n    issuer: https://sso.example.org\n    clientId: c\n    \"clientSecret\": |\n     hunter2secret\n"},
		{"escaped key", redactHead + "    \"client\\x53ecret\": hunter2secret\n"},
		{"explicit key", redactHead + "    ? clientSecret\n    : hunter2secret\n"},
		{"env ref then text", redactHead + "    clientSecret: ${KC_SECRET} hunter2secret\n"},
		{"text with env ref", redactHead + "    clientSecret: hunter2secret${KC}\n"},
		{"anchor elsewhere", "version: 1\nx: &s hunter2secret\n" + strings.TrimPrefix(redactHead, "version: 1\n") + "    clientSecret: *s\n"},
		{"anchor on the secret, alias elsewhere", redactHead + "    clientSecret: &s hunter2secret\n    note: *s\n"},
		{"other case of the key", redactHead + "    ClientSecret: hunter2secret\n"},
		{"second document", "version: 1\n---\n" + redactHead + "    clientSecret: hunter2secret\n"},
	}
	for _, c := range cases {
		out, why := redactFn(c.body)
		if why != nil {
			continue // not shown at all: no leak either
		}
		if strings.Contains(out, secret) {
			t.Errorf("%s: the secret is shown:\n%s", c.name, out)
		}
		if strings.Count(out, "\n") != strings.Count(c.body, "\n") {
			t.Errorf("%s: the lines changed: %d -> %d", c.name, strings.Count(c.body, "\n"), strings.Count(out, "\n"))
		}
	}
}

// R2-m1: what is not secret stays, so the line numbers of the problems still match.
func TestRedactKeepsTheRestOfTheFile(t *testing.T) {
	t.Parallel()
	in := "providers:\n  - id: a\n    clientSecret: plain # note\n  - id: b\n    clientSecret: \"quoted\"\n  - id: c\n    clientSecret: ${OK_ENV}\n  - {id: d, clientSecret: flow, name: kept}\n  - id: e\n    clientSecret: |\n      line one\n      line two\n    name: after\n"
	out, why := redactFn(in)
	if why != nil {
		t.Fatalf("a file that parses is not shown: %+v", why)
	}
	for _, leak := range []string{"plain", "quoted", "flow", "line one", "line two"} {
		if strings.Contains(out, leak) {
			t.Fatalf("%q leaks:\n%s", leak, out)
		}
	}
	for _, keep := range []string{"${OK_ENV}", "# note", "name: after", "name: kept", "- id: b"} {
		if !strings.Contains(out, keep) {
			t.Fatalf("%q lost:\n%s", keep, out)
		}
	}
	if strings.Count(out, "\n") != strings.Count(in, "\n") {
		t.Fatal("lines changed")
	}
}

// R2-m1: a file that does not parse is never shown, only the error with line and column.
func TestRedactShowsNothingOfAFileThatDoesNotParse(t *testing.T) {
	t.Parallel()
	in := redactHead + "    clientSecret: hunter2secret\n    broken: [unclosed\n"
	out, why := redactFn(in)
	if why == nil || out != "" {
		t.Fatalf("shown: %q %+v", out, why)
	}
	if why.Line < 1 || why.Column < 1 || strings.Contains(why.Message, "hunter2secret") {
		t.Fatalf("%+v", why)
	}
}

// Issue #91 (rights 9): a secret under a misspelled key is hidden too; the secret file's path is not a secret.
func TestRedactHidesSecretsUnderOtherKeysWithSecretInThem(t *testing.T) {
	t.Parallel()
	for _, key := range []string{"clientSecret2", "client_secret", "secret", "clientSecretValue", "Client-Secret"} {
		out, why := redactFn(redactHead + "    " + key + ": hunter2secret\n")
		if why != nil {
			continue
		}
		if strings.Contains(out, "hunter2secret") {
			t.Errorf("%s: the secret is shown:\n%s", key, out)
		}
	}
	out, why := redactFn(redactHead + "    clientSecretFile: secrets/kc.secret\n")
	if why != nil || !strings.Contains(out, "secrets/kc.secret") {
		t.Errorf("the path of the secret file is hidden: %v\n%s", why, out)
	}
}
