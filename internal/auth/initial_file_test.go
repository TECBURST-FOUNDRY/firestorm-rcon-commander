// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package auth

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
	"golang.org/x/crypto/bcrypt"
)

const seedPW = "correct horse battery"

func openSeed(t *testing.T, dir string, file string) (*Service, bool, error) {
	t.Helper()
	st, err := storetest.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return NewWithOptions(st, dir, Options{InitialPasswordFile: file, Cost: bcrypt.MinCost})
}

func writeSecret(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestInitialPasswordFromFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	s, created, err := openSeed(t, dir, writeSecret(t, seedPW))
	if err != nil || !created {
		t.Fatal(err, created)
	}
	if _, _, err := s.Login("c", "admin", seedPW); err != nil {
		t.Fatalf("operator password rejected: %v", err)
	}
	if s.InitialPassword() {
		t.Fatal("operator-chosen password must not be flagged initial")
	}
	if _, err := os.Stat(s.InitialPath()); !os.IsNotExist(err) {
		t.Fatalf("generated password file written: %v", err)
	}
}

func TestInitialPasswordFileTrimsOneNewline(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ content, want string }{
		"lf":         {seedPW + "\n", seedPW},
		"crlf":       {seedPW + "\r\n", seedPW},
		"two":        {seedPW + "\n\n", seedPW + "\n"},
		"space":      {seedPW + " \n", seedPW + " "},
		"leading":    {" " + seedPW, " " + seedPW},
		"no newline": {seedPW, seedPW},
	} {
		t.Run(name, func(t *testing.T) {
			s, _, err := openSeed(t, t.TempDir(), writeSecret(t, tc.content))
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err := s.Login("c", "admin", tc.want); err != nil {
				t.Fatalf("want %q accepted: %v", tc.want, err)
			}
		})
	}
}

func TestInitialPasswordFileErrors(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("x", MaxPasswordLen+1)
	for name, file := range map[string]string{
		"missing": filepath.Join(t.TempDir(), "nope"),
		"empty":   writeSecret(t, ""),
		"newline": writeSecret(t, "\n"),
		"short":   writeSecret(t, "short-pw\n"),
		"long":    writeSecret(t, long),
		"dir":     t.TempDir(),
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			_, _, err := openSeed(t, dir, file)
			if err == nil {
				t.Fatal("startup must fail")
			}
			if strings.Contains(err.Error(), "short-pw") || strings.Contains(err.Error(), long) {
				t.Fatalf("error leaks the value: %v", err)
			}
			if !strings.Contains(err.Error(), "initial-admin-password-file") {
				t.Fatalf("unclear error: %v", err)
			}
			if _, err := os.Stat(filepath.Join(dir, InitialFile)); !os.IsNotExist(err) {
				t.Fatal("must not fall back to a generated password")
			}
		})
	}
	_, _, err := openSeed(t, t.TempDir(), writeSecret(t, "short"))
	if !errors.Is(err, ErrWeak) {
		t.Fatalf("short file should wrap ErrWeak: %v", err)
	}
}

func TestInitialPasswordFileIgnoredWhenUsersExist(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	st, err := storetest.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	s, _, err := NewWithOptions(st, dir, Options{Cost: bcrypt.MinCost})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(s.InitialPath())
	pw := strings.TrimSpace(string(b))
	st.Close()
	// a broken file must not matter either: it is not read
	for _, f := range []string{writeSecret(t, seedPW), filepath.Join(t.TempDir(), "missing")} {
		s2, created, err := openSeed(t, dir, f)
		if err != nil || created {
			t.Fatal(err, created)
		}
		s2.Cost = 4
		if _, _, err := s2.Login("c", "admin", pw); err != nil {
			t.Fatalf("existing password changed: %v", err)
		}
		if _, _, err := s2.Login("c2", "admin", seedPW); err == nil {
			t.Fatal("file password must not be accepted")
		}
	}
}
