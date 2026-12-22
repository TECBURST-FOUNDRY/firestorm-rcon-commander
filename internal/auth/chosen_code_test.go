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
)

func chosenService(t *testing.T, dir, code string) (*Service, error) {
	t.Helper()
	st, err := storetest.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	s, _, err := NewWithOptions(st, dir, Options{Cost: 4, Setup: true, SetupCode: code})
	return s, err
}

func TestChosenSetupCodeIsNeverWritten(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	s, err := chosenService(t, dir, "my-own-secret-code-1")
	if err != nil {
		t.Fatal(err)
	}
	if !s.SetupOpen() || !s.SetupChosen() || s.SetupCode() != "" {
		t.Fatal("a chosen code opens the setup, is reported as chosen and is not shown")
	}
	if _, err := os.Stat(filepath.Join(dir, SetupFile)); !os.IsNotExist(err) {
		t.Fatal("a chosen code was written to disk")
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		b, _ := os.ReadFile(filepath.Join(dir, e.Name()))
		if strings.Contains(strings.ToUpper(string(b)), "MYOWNSECRETCODE1") {
			t.Fatalf("the chosen code is in %s", e.Name())
		}
	}
	// wrong code, then the right one in another spelling (case, dashes, spaces)
	if _, err := s.CompleteSetup("MYOWNSECRETCODE2", "boss", "", goodPW); !errors.Is(err, ErrSetupCode) {
		t.Fatalf("wrong code: %v", err)
	}
	if _, err := s.CompleteSetup(" my own secret code 1 ", "boss", "", goodPW); err != nil {
		t.Fatal(err)
	}
	if s.SetupOpen() {
		t.Fatal("the setup is still open after the first account")
	}
	// dead after the first account, though the variable stays
	if _, err := s.CompleteSetup("my-own-secret-code-1", "second", "", goodPW); !errors.Is(err, ErrSetupClosed) {
		t.Fatalf("second account: %v", err)
	}
}

func TestChosenSetupCodeNeedsSixteenCharacters(t *testing.T) {
	t.Parallel()
	if _, err := chosenService(t, t.TempDir(), "abcd-efgh-ijkl-mn"); !errors.Is(err, ErrChosenCodeShort) { // 14 after normalising
		t.Fatalf("short code: %v", err)
	}
	if _, err := chosenService(t, t.TempDir(), "abcd-efgh-ijkl-mnop"); err != nil { // 16
		t.Fatalf("16 characters: %v", err)
	}
}

func TestChosenSetupCodeIsIgnoredOnceAUserExists(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	s, err := chosenService(t, dir, "my-own-secret-code-1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CompleteSetup("my-own-secret-code-1", "boss", "", goodPW); err != nil {
		t.Fatal(err)
	}
	// the next start, variable unchanged (even one that would be too short now): no setup, no error
	for _, code := range []string{"my-own-secret-code-1", "x"} {
		again, _, err := NewWithOptions(s.db, dir, Options{Cost: 4, Setup: true, SetupCode: code})
		if err != nil {
			t.Fatal(err)
		}
		if again.SetupOpen() || again.SetupChosen() {
			t.Fatal("a chosen code opened the setup of an install with users")
		}
		if _, err := again.CompleteSetup(code, "evil", "", goodPW); !errors.Is(err, ErrSetupClosed) {
			t.Fatalf("setup with the leftover code: %v", err)
		}
	}
}

// A database that cannot be read is an error of its own, never "wrong code" (the API counts only ErrSetupCode as a guess).
func TestChosenSetupCodeDatabaseErrorIsNotAWrongCode(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	s, err := chosenService(t, dir, "my-own-secret-code-1")
	if err != nil {
		t.Fatal(err)
	}
	storetest.FailTable(t, s.db, "users")
	_, err = s.CompleteSetup("wrong-wrong-wrong-wrong", "boss", "", goodPW)
	if err == nil || errors.Is(err, ErrSetupCode) || errors.Is(err, ErrSetupClosed) {
		t.Fatalf("want a database error, got %v", err)
	}
	storetest.Heal(s.db)
	if !s.SetupOpen() {
		t.Fatal("the setup closed itself")
	}
}

func TestGeneratedSetupCodeIsShownOnlyThroughSetupCode(t *testing.T) {
	t.Parallel()
	s, err := chosenService(t, t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	if s.SetupChosen() || len(strings.ReplaceAll(s.SetupCode(), "-", "")) != 20 {
		t.Fatalf("generated code: %q", s.SetupCode())
	}
}

func TestChosenSetupCodeNeedsDifferentCharacters(t *testing.T) {
	t.Parallel()
	for _, c := range []string{"abababababababab", "aaaa-aaaa-aaaa-aaaa", "1234-5671-2345-6712-3456"} { // 2, 1 and 7 different
		if _, err := chosenService(t, t.TempDir(), c); !errors.Is(err, ErrChosenCodeWeak) || !errors.Is(err, ErrChosenCodeShort) {
			t.Errorf("%q: %v", c, err)
		}
	}
	if _, err := chosenService(t, t.TempDir(), "abcd-efgh-ijkl-mnop"); err != nil {
		t.Fatal(err)
	}
}
