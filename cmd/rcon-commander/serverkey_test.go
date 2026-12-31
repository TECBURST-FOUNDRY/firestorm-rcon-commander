// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/auth"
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

// SQLite too: without the key file the start is refused, again and again, and makes no new one.
func TestTheStartOnSQLiteRefusesAMissingServerPasswordKey(t *testing.T) {
	dir := t.TempDir()
	st, err := store.OpenLocked(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(oldServerRow); err != nil {
		t.Fatal(err)
	}
	// a second-factor secret, whose key file is gone too
	if _, err := st.DB.Exec(`INSERT INTO totp(user_id,secret_enc,created_at) VALUES('u','sealed','t')`); err != nil {
		t.Fatal(err)
	}
	if err := fleet.SealPasswords(context.Background(), st, func() (*secretbox.Box, error) { return fleet.NewBox(dir) }); err != nil {
		t.Fatalf("the first use: %v", err)
	}
	st.Close()
	key := filepath.Join(dir, fleet.KeyFile)
	if err := os.Rename(key, key+".away"); err != nil {
		t.Fatal(err)
	}
	before := listing(t, dir)
	for n := range 2 {
		got := make(chan error, 1)
		go func() { got <- run([]string{"127.0.0.1:0"}, dir, "http://127.0.0.1:1", "", options{}) }()
		select {
		case err := <-got:
			var km *store.KeyMismatchError
			if !errors.As(err, &km) || km.File != fleet.KeyFile || !km.Missing || !strings.Contains(err.Error(), "-accept-new-keys") ||
				strings.Join(km.Also, " ") != auth.MFAKeyFile || !strings.Contains(err.Error(), auth.MFAKeyFile) {
				t.Fatalf("start %d: %v", n, err)
			}
		case <-time.After(20 * time.Second):
			t.Fatalf("start %d: the commander runs without the key file", n)
		}
		if after := listing(t, dir); after != before {
			t.Fatalf("the refused start changed the folder: %s, before %s", after, before)
		}
	}
	if st, err = store.Open(dir); err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := checkServerPasswordKey(st, dir, true); err != nil {
		t.Fatalf("-accept-new-keys: %v", err)
	}
}

// The copy takes the lock of the data folder: a commander that runs there would go on writing to it.
func TestTheCopyIsRefusedBesideARunningCommander(t *testing.T) {
	dir := t.TempDir()
	st, err := store.OpenLocked(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	err = copySQLiteToPostgres(dir, "postgres://u:p@127.0.0.1:1/d?sslmode=disable", &bytes.Buffer{})
	if !errors.Is(err, store.ErrDataDirInUse) || !strings.Contains(err.Error(), "stop the commander") {
		t.Fatalf("%v", err)
	}
}

func listing(t *testing.T, dir string) string {
	t.Helper()
	es, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range es {
		names = append(names, e.Name())
	}
	return strings.Join(names, " ")
}
