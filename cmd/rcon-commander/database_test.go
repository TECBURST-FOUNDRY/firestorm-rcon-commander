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
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/auth"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/idp"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/privacy"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

func TestDatabaseURLComesFromTheEnvironmentOrAFileNeverBoth(t *testing.T) {
	const url = "postgres://app:s3cr3t-pw@db:5432/rcon"
	t.Setenv("PANEL_DATABASE_URL", "")
	if u, err := databaseURL(""); err != nil || u != "" {
		t.Fatalf("no setting is SQLite: %q %v", u, err)
	}
	file := filepath.Join(t.TempDir(), "url")
	os.WriteFile(file, []byte(url+"\n"), 0o600)
	if u, err := databaseURL(file); err != nil || u != url {
		t.Fatalf("file: %q %v", u, err)
	}
	t.Setenv("PANEL_DATABASE_URL", url)
	if u, err := databaseURL(""); err != nil || u != url {
		t.Fatalf("env: %q %v", u, err)
	}
	if _, err := databaseURL(file); err == nil {
		t.Fatal("both set was accepted")
	}
	t.Setenv("PANEL_DATABASE_URL", "")
	empty := filepath.Join(t.TempDir(), "empty")
	os.WriteFile(empty, []byte("\n"), 0o600)
	if _, err := databaseURL(empty); err == nil {
		t.Fatal("an empty file was accepted")
	}
	if _, err := databaseURL(filepath.Join(t.TempDir(), "missing")); err == nil || strings.Contains(err.Error(), "s3cr3t") {
		t.Fatalf("missing file: %v", err)
	}
}

// A URL that cannot be used is reported without any part of it, by every command that opens the database.
func TestNoCommandReportsTheDatabaseURL(t *testing.T) {
	const url = "postgres://app:s3cr3t-pw@127.0.0.1:1/rcon?sslmode=disable&connect_timeout=1"
	dir := t.TempDir()
	defer func(w time.Duration) { dbWait = w }(dbWait)
	dbWait = time.Second
	for name, run := range map[string]func() error{
		"reset":   func() error { return resetUserTwoFactor(dir, url, "admin") },
		"restore": func() error { return restoreAdminAccount(dir, url, &bytes.Buffer{}) },
		"enable":  func() error { return enableLocalLogin(dir, url, &bytes.Buffer{}) },
	} {
		start := time.Now()
		err := run()
		if err == nil || strings.Contains(err.Error(), "s3cr3t") {
			t.Fatalf("%s: %v", name, err)
		}
		if time.Since(start) > 90*time.Second {
			t.Fatalf("%s took %v", name, time.Since(start))
		}
	}
}

func TestRestoreAdminAndEnableLocalLoginOnTheConfiguredDatabase(t *testing.T) {
	dir := t.TempDir()
	st, err := storetest.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	au, _, err := auth.NewWithOptions(st, dir, auth.Options{Cost: 4, InitialPasswordFile: writePW(t)})
	if err != nil {
		t.Fatal(err)
	}
	admin, _ := au.UserByName("admin")
	st.DB.Exec(`DELETE FROM bindings`)
	if err := au.SetDisabled(admin.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := au.SetLocalLoginOff(true); err != nil {
		t.Fatal(err)
	}
	st.Close()

	var out bytes.Buffer
	if err := restoreAdminAccount(dir, storetest.DatabaseURL(dir), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "added") || !strings.Contains(out.String(), "enabled again") || !strings.Contains(out.String(), "restart") {
		t.Fatalf("report: %q", out.String())
	}
	out.Reset()
	if err := restoreAdminAccount(dir, storetest.DatabaseURL(dir), &out); err != nil || !strings.Contains(out.String(), "was there already") {
		t.Fatalf("second run: %q %v", out.String(), err)
	}
	if err := enableLocalLogin(dir, storetest.DatabaseURL(dir), &out); err != nil {
		t.Fatal(err)
	}
	st, _ = storetest.Open(dir)
	defer st.Close()
	var bindings, disabled int
	st.DB.QueryRow(`SELECT COUNT(*) FROM bindings WHERE role_id='super_admin' AND subject=? AND scope_kind='all'`, "user:"+admin.ID).Scan(&bindings)
	st.DB.QueryRow(`SELECT disabled FROM users WHERE id=?`, admin.ID).Scan(&disabled)
	au, _, _ = auth.New(st, dir)
	if bindings != 1 || disabled != 0 || au.LocalLoginOff() {
		t.Fatalf("bindings %d disabled %d off %v", bindings, disabled, au.LocalLoginOff())
	}
}

func TestRecoveryCommandsNeverStartAnInstall(t *testing.T) {
	dir := t.TempDir()
	if err := restoreAdminAccount(dir, "", &bytes.Buffer{}); err == nil {
		t.Fatal("restore-admin accepted a directory without a database")
	}
	if err := enableLocalLogin(dir, "", &bytes.Buffer{}); err == nil {
		t.Fatal("enable-local-login accepted a directory without a database")
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("the commands created files: %v", entries)
	}
}

func writePW(t *testing.T) string {
	p := filepath.Join(t.TempDir(), "pw")
	os.WriteFile(p, []byte("a-long-enough-password\n"), 0o600)
	return p
}

// -copy-sqlite-to-postgres: every table, the identity sequences, the row counts; a second run is refused.
func TestCopySQLiteToPostgres(t *testing.T) {
	if !storetest.OnPostgres() {
		t.Skip("PostgreSQL only")
	}
	dir := t.TempDir()
	src, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	au, _, err := auth.NewWithOptions(src, dir, auth.Options{Cost: 4, InitialPasswordFile: writePW(t)})
	if err != nil {
		t.Fatal(err)
	}
	admin, _ := au.UserByName("admin")
	src.DB.Exec(`INSERT INTO bans(name,ip,match_ip,reason,created_at) VALUES('x','1.2.3.4',1,'r','2026-01-01T00:00:00Z'),('y','1.2.3.5',1,'r','2026-01-01T00:00:00Z')`)
	src.DB.Exec(`INSERT INTO audit(ts,action) VALUES('2026-01-01T00:00:00Z','a')`)
	src.Close()

	target := t.TempDir()
	if _, err := storetest.Open(target); err != nil { // the schema of the target
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := copySQLiteToPostgres(dir, storetest.DatabaseURL(target), &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "bans") || !strings.Contains(out.String(), "copied") {
		t.Fatalf("report: %q", out.String())
	}
	dst, _ := storetest.Open(target)
	defer dst.Close()
	var name string
	if err := dst.DB.QueryRow(`SELECT username FROM users WHERE id=?`, admin.ID).Scan(&name); err != nil || name != "admin" {
		t.Fatalf("the admin was not copied: %q %v", name, err)
	}
	// the next id comes after the copied ones
	id, err := store.InsertID(dst.DB, `INSERT INTO bans(name,reason,created_at) VALUES('z','r','t')`)
	if err != nil || id != 3 {
		t.Fatalf("next ban id %d: %v", id, err)
	}
	if err := copySQLiteToPostgres(dir, storetest.DatabaseURL(target), &out); err == nil || !strings.Contains(err.Error(), "empty") {
		t.Fatalf("a second copy into a used database: %v", err)
	}
	// SQLite is only read: the file still opens and holds its rows
	again, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	var n int
	again.DB.QueryRow(`SELECT COUNT(*) FROM bans`).Scan(&n)
	if n != 2 {
		t.Fatalf("the source changed: %d bans", n)
	}
	_ = context.Background
}

// Review 1, B2, B5, M3: the copy stores the check values of the key files, refuses a missing key file while sealed
// rows exist, cleans text PostgreSQL cannot hold, carries big integers and does not reuse ids SQLite gave away.
func TestCopyKeepsKeyChecksCleansTextAndKeepsIds(t *testing.T) {
	if !storetest.OnPostgres() {
		t.Skip("PostgreSQL only")
	}
	dir := t.TempDir()
	src, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO totp(user_id,secret_enc,last_step,created_at) VALUES('u1','sealed',9223372036854775807,'2026-01-01T00:00:00Z')`,
		`INSERT INTO bans(name,reason,created_at) VALUES('x','r','t'),('y','r','t'),('z','r','t')`,
		`DELETE FROM bans WHERE name='z'`,
	} {
		if _, err := src.DB.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if _, err := src.DB.Exec(`INSERT INTO audit(ts,action,target,detail) VALUES('2026-01-01T00:00:00Z','a',?,'x')`, "/api/roles/\xff\x00"); err != nil {
		t.Fatal(err)
	}
	src.Close()
	target := t.TempDir()
	if _, err := storetest.Open(target); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	// the key file is missing while a second-factor secret is sealed: refused, nothing written
	err = copySQLiteToPostgres(dir, storetest.DatabaseURL(target), &out)
	if err == nil || !strings.Contains(err.Error(), auth.MFAKeyFile) {
		t.Fatalf("a missing key file with sealed rows: %v", err)
	}
	key := bytes.Repeat([]byte{7}, 32)
	if err := os.WriteFile(filepath.Join(dir, auth.MFAKeyFile), key, 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := copySQLiteToPostgres(dir, storetest.DatabaseURL(target), &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "changed") {
		t.Fatalf("the report does not say that text was changed: %q", out.String())
	}
	dst, _ := storetest.Open(target)
	defer dst.Close()
	if v, found, err := dst.SettingErr("key-check:" + auth.MFAKeyFile); err != nil || !found || v != store.KeyCheck(key) {
		t.Fatalf("the check value of the key file: %q %v %v", v, found, err)
	}
	var tgt string
	var step int64
	dst.DB.QueryRow(`SELECT target FROM audit`).Scan(&tgt)
	dst.DB.QueryRow(`SELECT last_step FROM totp`).Scan(&step)
	if tgt != "/api/roles/�" || step != 9223372036854775807 {
		t.Fatalf("target %q, last_step %d", tgt, step)
	}
	if id, err := store.InsertID(dst.DB, `INSERT INTO bans(name,reason,created_at) VALUES('n','r','t')`); err != nil || id != 4 {
		t.Fatalf("an id SQLite gave away was reused: %d %v", id, err)
	}
}

// The chat moderation tables go over with their ids: a deletion keeps its number, the next one comes after it, and the
// rows of the other three tables arrive as they were. Runs on PostgreSQL only (it needs a target).
func TestCopyCarriesTheChatModerationTables(t *testing.T) {
	if !storetest.OnPostgres() {
		t.Skip("PostgreSQL only")
	}
	dir := t.TempDir()
	src, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO chat_checks(id,server_id,ts,channel,state,request) VALUES('c1','s1','2026-01-01T00:00:00Z','all','ready','{}')`,
		`INSERT INTO chat_check_authors(check_id,author,author_key) VALUES('c1',1,'k_aa'),('c1',2,'k_bb')`,
		`INSERT INTO chat_sources(server_id,source) VALUES('s1','src')`,
		`INSERT INTO chat_deletions(kind,payload,created_at) VALUES('check','a','t'),('check','b','t'),('check','c','t')`,
		`DELETE FROM chat_deletions WHERE payload='c'`,
	} {
		if _, err := src.DB.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	src.Close()
	target := t.TempDir()
	if _, err := storetest.Open(target); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	// the author keys were made with the identifier key: without its file nothing is copied
	if err := copySQLiteToPostgres(dir, storetest.DatabaseURL(target), &out); err == nil || !strings.Contains(err.Error(), privacy.KeyFile) {
		t.Fatalf("a missing key file with checks in the database: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, privacy.KeyFile), bytes.Repeat([]byte{9}, 32), 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := copySQLiteToPostgres(dir, storetest.DatabaseURL(target), &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	dst, _ := storetest.Open(target)
	defer dst.Close()
	var checks, authors, deletions int
	dst.DB.QueryRow(`SELECT COUNT(*) FROM chat_checks`).Scan(&checks)
	dst.DB.QueryRow(`SELECT COUNT(*) FROM chat_check_authors`).Scan(&authors)
	dst.DB.QueryRow(`SELECT COUNT(*) FROM chat_deletions`).Scan(&deletions)
	if checks != 1 || authors != 2 || deletions != 2 {
		t.Fatalf("copied %d checks, %d authors, %d deletions", checks, authors, deletions)
	}
	if id, err := store.InsertID(dst.DB, `INSERT INTO chat_deletions(kind,payload,created_at) VALUES('check','n','t')`); err != nil || id != 4 {
		t.Fatalf("an id SQLite gave away was reused: %d %v", id, err)
	}
}

// The key files know what chat moderation keeps with them: a new provider key would make the stored key of the service
// unreadable, a new identifier key would lose the players the service holds checks of.
func TestKeyFileInfosKnowAboutChatModeration(t *testing.T) {
	st, err := storetest.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	sealed := func(file string) bool {
		var n int
		if err := st.DB.QueryRow(keyFiles[file].Sealed).Scan(&n); err != nil {
			t.Fatalf("%s: %v", file, err)
		}
		return n != 0
	}
	if sealed(idp.KeyFile) || sealed(privacy.KeyFile) {
		t.Fatal("sealed in an empty database")
	}
	st.SetSetting("chat_moderation_key_enc", "sealed")
	if !sealed(idp.KeyFile) {
		t.Error("the sealed key of the chat moderation service is not noticed")
	}
	st.SetSetting("chat_moderation_key_enc", "")
	if sealed(idp.KeyFile) {
		t.Error("an empty key counts as sealed")
	}
	if _, err := st.DB.Exec(`INSERT INTO chat_deletions(kind,payload,created_at) VALUES('check','x','2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	if !sealed(privacy.KeyFile) {
		t.Error("an open deletion is not noticed")
	}
	st.DB.Exec(`UPDATE chat_deletions SET done_at='2026-01-02T00:00:00Z'`)
	if sealed(privacy.KeyFile) {
		t.Error("a deletion that is done counts")
	}
	if _, err := st.DB.Exec(`INSERT INTO chat_checks(id,server_id,ts,channel,state) VALUES('c','s','2026-01-01T00:00:00Z','all','scored')`); err != nil {
		t.Fatal(err)
	}
	if !sealed(privacy.KeyFile) {
		t.Error("a stored check is not noticed")
	}
	for _, f := range []string{idp.KeyFile, privacy.KeyFile} {
		if !strings.Contains(keyFiles[f].Lost, "chat moderation") {
			t.Errorf("%s: %s", f, keyFiles[f].Lost)
		}
	}
}

// Review 1, M5: the URL is not left in the environment that update commands and systemctl inherit.
func TestTheDatabaseURLIsRemovedFromTheEnvironmentAfterItWasRead(t *testing.T) {
	t.Setenv("PANEL_DATABASE_URL", "postgres://u:s3cr3t@h/d")
	u, err := takeDatabaseURL("")
	if err != nil || u == "" {
		t.Fatalf("%q %v", u, err)
	}
	if v, ok := os.LookupEnv("PANEL_DATABASE_URL"); ok {
		t.Fatalf("still set: %q", v)
	}
}

// Fix 1 of #90: two commanders on one SQLite data folder write to the same file and each keeps its own copy of
// the rights it read; the second one is refused with a sentence.
func TestSecondCommanderOnTheSameDataFolderIsRefused(t *testing.T) {
	storetest.SkipOnPostgres(t, "the lock of a SQLite data folder")
	dir := t.TempDir()
	first, err := openDatabase(context.Background(), dir, "", openOptions{lock: true})
	if err != nil {
		t.Fatal(err)
	}
	second, err := openDatabase(context.Background(), dir, "", openOptions{lock: true})
	if err == nil {
		second.Close()
		first.Close()
		t.Fatal("a second commander opened the data folder of a running one")
	}
	msg := plainStartError(err)
	if !strings.Contains(msg, "already running with this data folder") || strings.Contains(msg, "another port") {
		t.Errorf("the sentence for a person who started it twice: %q", msg)
	}
	first.Close()
	again, err := openDatabase(context.Background(), dir, "", openOptions{lock: true})
	if err != nil {
		t.Fatalf("the lock stays after the first commander closed: %v", err)
	}
	again.Close()
}

// The recovery commands (reset a password and so on) run while no commander is up, and may run beside one.
func TestRecoveryCommandsDoNotTakeTheLock(t *testing.T) {
	storetest.SkipOnPostgres(t, "the lock of a SQLite data folder")
	dir := t.TempDir()
	first, err := openDatabase(context.Background(), dir, "", openOptions{lock: true})
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	rec, err := openDatabase(context.Background(), dir, "", openOptions{})
	if err != nil {
		t.Fatalf("a recovery command is refused: %v", err)
	}
	rec.Close()
}
