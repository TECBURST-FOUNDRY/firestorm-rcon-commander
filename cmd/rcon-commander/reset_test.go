// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/auth"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

func TestResetUserTwoFactorFromTheCommandLine(t *testing.T) {
	dir := t.TempDir()
	st, err := storetest.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	au, _, err := auth.New(st, dir)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := au.UserByName("admin")
	if _, err := au.AddPasskey(u.ID, "key", "cred-1", "{}"); err != nil || !au.HasSecondFactor(u.ID) {
		t.Fatal(err)
	}
	st.Close()
	if err := resetUserTwoFactor(dir, storetest.DatabaseURL(dir), "admin"); err != nil {
		t.Fatal(err)
	}
	if err := resetUserTwoFactor(dir, storetest.DatabaseURL(dir), "nobody"); err == nil {
		t.Error("an unknown user was accepted")
	}
	st, _ = storetest.Open(dir)
	defer st.Close()
	au, _, _ = auth.New(st, dir)
	if au.HasSecondFactor(u.ID) {
		t.Error("the second factor is still there")
	}
}

func TestResetTwoFactorNeverStartsAnInstall(t *testing.T) {
	dir := t.TempDir()
	if err := resetUserTwoFactor(dir, "", "admin"); err == nil { // SQLite: no panel.db in the directory
		t.Fatal("a directory without a database was accepted")
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("the command created files in a wrong data directory: %v", entries)
	}
}

// Review of PR #54, minor 8: a database without users is no install to repair; the command must not make an admin.
func TestResetTwoFactorRefusesADatabaseWithoutUsers(t *testing.T) {
	dir := t.TempDir()
	st, err := storetest.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	if err := resetUserTwoFactor(dir, storetest.DatabaseURL(dir), "admin"); err == nil {
		t.Fatal("a database without users was accepted")
	}
	if _, err := os.Stat(filepath.Join(dir, auth.InitialFile)); err == nil {
		t.Fatal("the command wrote an initial admin password")
	}
	st, _ = storetest.Open(dir)
	defer st.Close()
	var n int
	st.DB.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&n)
	if n != 0 {
		t.Fatalf("the command made %d user(s)", n)
	}
}
