// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func check(t *testing.T, content string) (code int, out, errOut string) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "commander.yaml")
	os.WriteFile(p, []byte(content), 0o600)
	var o, e bytes.Buffer
	code = runCheckConfig(p, &o, &e)
	return code, o.String(), strings.ReplaceAll(e.String(), filepath.Dir(p)+"/", "")
}

func TestCheckConfigExitsNonZeroWithLinePreciseErrors(t *testing.T) {
	t.Parallel()
	code, _, errOut := check(t, "version: 1\nroles:\n  - name: R\n    permissions: [servers.view, servers.fly]\n")
	if code != 1 || !strings.Contains(errOut, "commander.yaml:4:33: unknown permission \"servers.fly\"") {
		t.Fatalf("%d %q", code, errOut)
	}
	code, _, errOut = check(t, "version: 1\nproviders:\n  - id: kc\n    kind: oidc\n    name: KC\n    issuer: https://a.example\n    clientId: c\n    clientSecret: hunter2\n")
	if code != 1 || !strings.Contains(errOut, "commander.yaml:8:19:") || strings.Contains(errOut, "hunter2") {
		t.Fatalf("%d %q", code, errOut)
	}
	code, _, errOut = check(t, "version: 1\nproviders:\n  - id: kc\n    kind: oidc\n    name: KC\n    issuer: https://a.example\n    clientId: c\n    clientSecretFile: /nonexistent/s\n")
	if code != 1 || !strings.Contains(errOut, "commander.yaml:8:23:") {
		t.Fatalf("a missing secret file: %d %q", code, errOut)
	}
}

func TestCheckConfigAcceptsAGoodFile(t *testing.T) {
	t.Parallel()
	code, out, errOut := check(t, "version: 1\nsettings:\n  localLogin: true\n")
	if code != 0 || !strings.Contains(out, "ok") || errOut != "" {
		t.Fatalf("%d %q %q", code, out, errOut)
	}
}

func TestCheckConfigWithAMissingFile(t *testing.T) {
	t.Parallel()
	var o, e bytes.Buffer
	if code := runCheckConfig(filepath.Join(t.TempDir(), "nope.yaml"), &o, &e); code != 2 {
		t.Fatalf("%d", code)
	}
}
