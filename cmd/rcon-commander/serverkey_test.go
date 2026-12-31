// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/fleet"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/keyfile"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/secretbox"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

const oldServerRow = `INSERT INTO servers(id,name,host,rcon_port,password,created_at) VALUES('old','Old','h',1,'old-clear-password','2026-01-01T00:00:00Z')`

// The key check knows the key file of the RCON passwords and sees whether one is sealed.
func TestTheServerPasswordKeyIsChecked(t *testing.T) {
	dir := t.TempDir()
	st, err := storetest.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	sealed := func() (n int) {
		t.Helper()
		if err := st.DB.QueryRow(keyFiles[fleet.KeyFile].Sealed).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return
	}
	if _, err := st.DB.Exec(oldServerRow); err != nil {
		t.Fatal(err)
	}
	if sealed() != 0 {
		t.Fatal("a clear password counts as sealed")
	}
	if err := fleet.SealPasswords(context.Background(), st, func() (*secretbox.Box, error) { return fleet.NewBox(dir) }); err != nil {
		t.Fatal(err)
	}
	if sealed() != 1 {
		t.Fatal("a sealed password is not seen")
	}
}

// PostgreSQL: a missing or another key file is refused at the start; -accept-new-keys starts.
func TestTheStartRefusesAnotherServerPasswordKey(t *testing.T) {
	if !storetest.OnPostgres() {
		t.Skip("PostgreSQL only")
	}
	defer func() { keyfile.Guard = nil }()
	schema, data := t.TempDir(), t.TempDir()
	first, err := storetest.Open(schema)
	if err != nil {
		t.Fatal(err)
	}
	first.Close()
	start := func(dir string, accept bool) error {
		st, err := openDatabase(context.Background(), dir, storetest.DatabaseURL(schema), openOptions{acceptNewKeys: accept})
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		_, err = fleet.NewBox(dir)
		return err
	}
	if err := start(data, false); err != nil {
		t.Fatalf("the first use: %v", err)
	}
	empty, wrong := t.TempDir(), t.TempDir()
	if err := start(empty, false); err == nil || !strings.Contains(err.Error(), fleet.KeyFile) || !strings.Contains(err.Error(), "entered again") {
		t.Fatalf("a missing key file: %v", err)
	}
	if _, err := os.Stat(filepath.Join(empty, fleet.KeyFile)); err == nil {
		t.Error("the refused new key was kept")
	}
	os.WriteFile(filepath.Join(wrong, fleet.KeyFile), bytes.Repeat([]byte{7}, keyfile.Size), 0o600)
	if err := start(wrong, false); err == nil || !strings.Contains(err.Error(), fleet.KeyFile) {
		t.Fatalf("another key file: %v", err)
	}
	if err := start(data, false); err != nil {
		t.Fatalf("the right key file: %v", err)
	}
	if err := start(empty, true); err != nil {
		t.Fatalf("-accept-new-keys: %v", err)
	}
}

// -copy-sqlite-to-postgres seals what is still clear before it copies, and refuses a lost key file.
func TestTheCopyHoldsNoClearPassword(t *testing.T) {
	if !storetest.OnPostgres() {
		t.Skip("PostgreSQL only")
	}
	dir, target := t.TempDir(), t.TempDir()
	src, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := src.DB.Exec(oldServerRow); err != nil {
		t.Fatal(err)
	}
	src.Close()
	dst, err := storetest.Open(target)
	if err != nil {
		t.Fatal(err)
	}
	defer dst.Close()
	var out bytes.Buffer
	if err := copySQLiteToPostgres(dir, storetest.DatabaseURL(target), &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	var clear, sealed string
	if err := dst.DB.QueryRow(`SELECT password,password_enc FROM servers WHERE id='old'`).Scan(&clear, &sealed); err != nil || clear != "" || sealed == "" || strings.Contains(sealed, "old-clear") {
		t.Fatalf("password %q, password_enc %q, %v", clear, sealed, err)
	}
	key, _ := os.ReadFile(filepath.Join(dir, fleet.KeyFile))
	if v, found, err := dst.SettingErr("key-check:" + fleet.KeyFile); err != nil || !found || v != store.KeyCheck(key) {
		t.Fatalf("the check value of the key file: %q %v %v", v, found, err)
	}
	os.Remove(filepath.Join(dir, fleet.KeyFile))
	if _, err := dst.DB.Exec(`DELETE FROM servers`); err != nil {
		t.Fatal(err)
	}
	if err := copySQLiteToPostgres(dir, storetest.DatabaseURL(target), &out); err == nil || !strings.Contains(err.Error(), fleet.KeyFile) {
		t.Fatalf("a missing key file: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, fleet.KeyFile)); err == nil {
		t.Error("the copy made a new key for values it cannot open")
	}
}
