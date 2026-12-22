// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package store_test

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/keyfile"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

// An empty data directory must not silently replace a key the database was sealed with.
func TestKeyGuardRefusesAKeyThatDoesNotFitTheDatabase(t *testing.T) {
	st, err := storetest.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	lost := map[string]store.KeyInfo{"k": {Lost: "everything sealed with k is lost"}}
	keyfile.Guard = st.KeyGuard(false, lost)
	defer func() { keyfile.Guard = nil }()

	dirA := t.TempDir()
	a, err := keyfile.Load(dirA, "k") // first use: the check value is stored
	if err != nil {
		t.Fatal(err)
	}
	if again, err := keyfile.Load(dirA, "k"); err != nil || string(again) != string(a) {
		t.Fatalf("the same key: %v", err)
	}
	dirB := t.TempDir() // an empty data directory
	_, err = keyfile.Load(dirB, "k")
	var km *store.KeyMismatchError
	if !errors.As(err, &km) || !km.Missing || !strings.Contains(err.Error(), "-accept-new-keys") || !strings.Contains(err.Error(), "k") {
		t.Fatalf("a new key for a known database was accepted or badly explained: %v", err)
	}
	if _, serr := os.Stat(dirB + "/k"); serr == nil {
		t.Fatal("the refused key file was left behind")
	}
	// another existing key file: not this database's
	os.WriteFile(dirB+"/k", bytes.Repeat([]byte{7}, keyfile.Size), 0o600)
	if _, err := keyfile.Load(dirB, "k"); !errors.As(err, &km) || km.Missing {
		t.Fatalf("a wrong key file was accepted: %v", err)
	}
	// -accept-new-keys starts anyway and the new key is the one remembered
	keyfile.Guard = st.KeyGuard(true, lost)
	if _, err := keyfile.Load(dirB, "k"); err != nil {
		t.Fatal(err)
	}
	keyfile.Guard = st.KeyGuard(false, lost)
	if _, err := keyfile.Load(dirB, "k"); err != nil {
		t.Fatalf("the accepted key is not the remembered one: %v", err)
	}
}

func TestKeyGuardRefusesWhenTheDatabaseDoesNotAnswer(t *testing.T) {
	st, err := storetest.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	keyfile.Guard = st.KeyGuard(false, nil)
	defer func() { keyfile.Guard = nil }()
	storetest.FailAll(t, st)
	dir := t.TempDir()
	if _, err := keyfile.Load(dir, "k"); !errors.Is(err, store.ErrKeyUnchecked) {
		t.Fatalf("%v", err)
	}
	if _, serr := os.Stat(dir + "/k"); serr == nil {
		t.Fatal("a key that could not be checked was kept")
	}
}

// Review 1 of the PostgreSQL PR, B5: a key the program just made, for a database that holds values sealed with that
// file but no check value yet (a database that was copied), is refused; -accept-new-keys is the way out.
func TestKeyGuardRefusesANewKeyWhereSealedValuesExist(t *testing.T) {
	st, err := storetest.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	keys := map[string]store.KeyInfo{
		"sealed": {Lost: "the sealed values are lost", Sealed: `SELECT CASE WHEN EXISTS (SELECT 1 FROM totp) THEN 1 ELSE 0 END`},
		"plain":  {Lost: "nothing"},
	}
	if _, err := st.DB.Exec(`INSERT INTO totp(user_id,secret_enc,created_at) VALUES('u','x','t')`); err != nil {
		t.Fatal(err)
	}
	keyfile.Guard = st.KeyGuard(false, keys)
	defer func() { keyfile.Guard = nil }()
	dir := t.TempDir()
	var km *store.KeyMismatchError
	if _, err := keyfile.Load(dir, "sealed"); !errors.As(err, &km) || !km.Missing {
		t.Fatalf("a new key was accepted where sealed values exist: %v", err)
	}
	if _, serr := os.Stat(dir + "/sealed"); serr == nil {
		t.Fatal("the refused key file was left behind")
	}
	if _, err := keyfile.Load(dir, "plain"); err != nil { // nothing is sealed with this one
		t.Fatalf("%v", err)
	}
	// an existing key file with no check value is adopted (a database from before the guard)
	os.WriteFile(dir+"/sealed", bytes.Repeat([]byte{7}, keyfile.Size), 0o600)
	if _, err := keyfile.Load(dir, "sealed"); err != nil {
		t.Fatalf("an existing key file was refused: %v", err)
	}
	// the way out
	other := t.TempDir()
	st.DB.Exec(`DELETE FROM settings WHERE key LIKE 'key-check:%'`)
	keyfile.Guard = st.KeyGuard(true, keys)
	if _, err := keyfile.Load(other, "sealed"); err != nil {
		t.Fatalf("-accept-new-keys did not let the start through: %v", err)
	}
}
