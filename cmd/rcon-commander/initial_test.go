// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package main

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

func TestInitialPasswordPath(t *testing.T) {
	cred := t.TempDir()
	t.Setenv("CREDENTIALS_DIRECTORY", cred)
	if got := initialPasswordPath(""); got != "" {
		t.Fatalf("no credential file yet: %q", got)
	}
	f := filepath.Join(cred, "initial-admin-password")
	os.WriteFile(f, []byte("x"), 0o600)
	if got := initialPasswordPath(""); got != f {
		t.Fatalf("credential not used: %q", got)
	}
	if got := initialPasswordPath("/explicit"); got != "/explicit" {
		t.Fatalf("flag must win: %q", got)
	}
	t.Setenv("CREDENTIALS_DIRECTORY", "")
	if got := initialPasswordPath(""); got != "" {
		t.Fatalf("%q", got)
	}
}

func TestSetupAuthLogsNoPassword(t *testing.T) {
	const pw = "s3cret-value-from-file"
	secret := filepath.Join(t.TempDir(), "pw")
	os.WriteFile(secret, []byte(pw+"\n"), 0o600)
	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)

	dir := t.TempDir()
	st, err := storetest.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	au, err := setupAuth(st, dir, secret, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := au.Login("c", "admin", pw); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "initial-admin-password")); !os.IsNotExist(err) {
		t.Fatal("generated file written")
	}
	if !strings.Contains(buf.String(), "first start") || !strings.Contains(buf.String(), secret) {
		t.Fatalf("first-start log: %q", buf.String())
	}

	// second start: file ignored, one info line, no value
	buf.Reset()
	if _, err := setupAuth(st, dir, secret, ""); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(buf.String(), "\n"); n != 1 || !strings.Contains(buf.String(), "ignored") {
		t.Fatalf("want one ignore line: %q", buf.String())
	}
	if strings.Contains(buf.String(), pw) {
		t.Fatal("log leaks the password")
	}

	// a broken file on a fresh install: error, value-free
	dir2 := t.TempDir()
	st2, _ := storetest.Open(dir2)
	defer st2.Close()
	short := filepath.Join(t.TempDir(), "s")
	os.WriteFile(short, []byte("shortpw"), 0o600)
	if _, err := setupAuth(st2, dir2, short, ""); err == nil || strings.Contains(err.Error(), "shortpw") {
		t.Fatalf("want value-free error: %v", err)
	}
}

func TestSetupAuthWithoutPasswordFileWritesASetupCode(t *testing.T) {
	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)
	dir := t.TempDir()
	st, err := storetest.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	au, err := setupAuth(st, dir, "", "")
	if err != nil || !au.SetupOpen() {
		t.Fatalf("setup should be open: %v", err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "setup-code"))
	code := strings.TrimSpace(string(b))
	if code == "" || strings.Contains(buf.String(), code) || !strings.Contains(buf.String(), filepath.Join(dir, "setup-code")) {
		t.Fatalf("the log names the path and never the value: %q", buf.String())
	}
	if _, err := os.Stat(filepath.Join(dir, "initial-admin-password")); !os.IsNotExist(err) {
		t.Fatal("generated password file written in setup mode")
	}
}

func TestParseSourceURL(t *testing.T) {
	for _, ok := range []string{"https://github.com/TECBURST-FOUNDRY/firestorm-rcon-commander", "http://git.example.org/x?y=1"} {
		if got, err := parseSourceURL(ok); err != nil || got != ok {
			t.Errorf("%s: %q %v", ok, got, err)
		}
	}
	for _, bad := range []string{"", "javascript:alert(1)", "ftp://x/y", "//x/y", "https://", "https://user:pw@host/x", "not a url", "https://a b/"} {
		if _, err := parseSourceURL(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
