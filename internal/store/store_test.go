// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package store

import (
	"bytes"
	"database/sql"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOpenMigratesAndSettings(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetSetting("k", "v"); err != nil || s.Setting("k") != "v" {
		t.Fatal("setting roundtrip failed")
	}
	s.Close()
	s, err = Open(dir) // second open must not re-run migrations
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if s.Setting("k") != "v" {
		t.Fatal("data lost on reopen")
	}
}

// rawSQLite opens a database file without the program's own setup, to build one of an older version. It never waits for
// the disk: every statement is a transaction of its own there, and hundreds of them took minutes on a busy computer.
func rawSQLite(path string) (*sql.DB, error) {
	return sql.Open("sqlite", "file:"+path+"?_pragma=synchronous(OFF)")
}

// v1Database builds a database shaped like a deployed version-1 install
// (with rows) and returns its path.
func v1Database(t *testing.T) string {
	path := filepath.Join(t.TempDir(), "panel.db")
	db, err := rawSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	must := func(q string, a ...any) {
		t.Helper()
		if _, err := db.Exec(q, a...); err != nil {
			t.Fatal(err)
		}
	}
	must(`CREATE TABLE schema_version (version INTEGER NOT NULL)`)
	must(migrations[0])
	must(`INSERT INTO schema_version(version) VALUES (1)`)
	must(`INSERT INTO settings(key,value) VALUES('admin_password_hash','$2a$10$hash'),('admin_password_initial','0')`)
	must(`INSERT INTO auth_sessions(token_hash,created_at,expires_at) VALUES('x','2026-01-01T00:00:00Z','2099-01-01T00:00:00Z')`)
	must(`INSERT INTO servers(id,name,host,rcon_port,created_at) VALUES('home','Home','h',1,'2026-01-01T00:00:00Z')`)
	must(`INSERT INTO bans(name,hwid,reason,server_id,created_at) VALUES('A','h1','r','home','2026-01-01T00:00:00Z'),('B','h2','r',NULL,'2026-01-01T00:00:00Z')`)
	must(`INSERT INTO modlog(server_id,day,ts,kind,text) VALUES('home','2026-01-01','2026-01-01T00:00:00Z','chat','hi')`)
	db.Close()
	return path
}

// TestMigrateExistingInstall migrates a version-1 install.
func TestMigrateExistingInstall(t *testing.T) {
	path := v1Database(t)

	s, err := OpenFile(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var id, hash, role, scope string
	if err := s.DB.QueryRow(`SELECT id,password_hash FROM users WHERE username='ADMIN'`).Scan(&id, &hash); err != nil || hash != "$2a$10$hash" {
		t.Fatalf("admin user: %v %q", err, hash)
	}
	if err := s.DB.QueryRow(`SELECT role_id,scope_kind FROM bindings WHERE subject=?`, "user:"+id).Scan(&role, &scope); err != nil || role != "super_admin" || scope != "all" {
		t.Fatalf("binding: %v %s %s", err, role, scope)
	}
	var n int
	s.DB.QueryRow(`SELECT COUNT(*) FROM auth_sessions`).Scan(&n)
	if n != 0 {
		t.Fatal("old sessions must be dropped")
	}
	if s.Setting("admin_password_hash") != "" || s.Setting("admin_password_initial") != "0" {
		t.Fatal("hash must move to users, initial flag stays")
	}
	var nullSources int
	s.DB.QueryRow(`SELECT COUNT(*) FROM bans WHERE sources IS NULL`).Scan(&nullSources)
	if nullSources != 2 {
		t.Fatalf("bans from before the sources column have unknown sources: %d", nullSources)
	}
	var reachA, reachB string
	s.DB.QueryRow(`SELECT reach FROM bans WHERE name='A'`).Scan(&reachA)
	s.DB.QueryRow(`SELECT reach FROM bans WHERE name='B'`).Scan(&reachB)
	if reachA != "server" || reachB != "all" {
		t.Fatalf("reach %s %s", reachA, reachB)
	}
	var actor string
	if err := s.DB.QueryRow(`SELECT actor FROM modlog`).Scan(&actor); err != nil {
		t.Fatal(err)
	}
}

func TestFreshInstallHasNoUsers(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var n int
	s.DB.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&n)
	if n != 0 {
		t.Fatalf("users %d", n)
	}
}

// M11: migration 2 deletes admin_password_hash; the database is copied first, once.
func TestMigrationTwoKeepsABackup(t *testing.T) {
	path := v1Database(t)
	s, err := OpenFile(path)
	if err != nil {
		t.Fatal(err)
	}
	backup := path + ".pre-rbac"
	fi, err := os.Stat(backup)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("backup: %v %v", err, fi)
	}
	var h string
	s.Close()
	db, err := sql.Open("sqlite", "file:"+backup+"?mode=ro&immutable=1")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.QueryRow(`SELECT value FROM settings WHERE key='admin_password_hash'`).Scan(&h); err != nil || h != "$2a$10$hash" {
		t.Fatalf("the backup still has the v1 hash: %v %q", err, h)
	}
	var v int
	db.QueryRow(`SELECT MAX(version) FROM schema_version`).Scan(&v)
	if v != 1 {
		t.Fatalf("the backup is the database as it was before migration 2: version %d", v)
	}
}

func TestBackupIsNotOverwrittenAndFreshInstallsHaveNone(t *testing.T) {
	path := v1Database(t)
	backup := path + ".pre-rbac"
	if err := os.WriteFile(backup, []byte("an older copy"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := OpenFile(path)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	if b, _ := os.ReadFile(backup); string(b) != "an older copy" {
		t.Fatalf("an existing backup must stay: %q", b)
	}
	fresh := filepath.Join(t.TempDir(), "panel.db")
	s, err = OpenFile(fresh)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	if _, err := os.Stat(fresh + ".pre-rbac"); err == nil {
		t.Fatal("a new database has nothing to back up")
	}
}

// m7: an existing backup is kept and the log says so; an empty one (a crash between create and copy) is redone; a
// backup that cannot be written stops the migration, the database stays at version 1.
func TestBackupFailuresAreNotSilent(t *testing.T) {
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	path := v1Database(t)
	if err := os.WriteFile(path+".pre-rbac", []byte("an older copy"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := OpenFile(path)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	if !strings.Contains(buf.String(), path+".pre-rbac") || !strings.Contains(buf.String(), "keeping") {
		t.Fatalf("the kept backup must be logged: %q", buf.String())
	}

	path = v1Database(t)
	if err := os.WriteFile(path+".pre-rbac", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	s, err = OpenFile(path)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	if fi, err := os.Stat(path + ".pre-rbac"); err != nil || fi.Size() == 0 {
		t.Fatalf("an empty leftover is no backup: %v %v", fi, err)
	}

	path = v1Database(t)
	if err := os.Mkdir(path+".pre-rbac", 0o700); err != nil { // cannot be written
		t.Fatal(err)
	}
	if s, err := OpenFile(path); err == nil {
		s.Close()
		t.Fatal("the migration must stop when the backup fails")
	}
	os.Remove(path + ".pre-rbac")
	s, err = OpenFile(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
}

// openAtVersion opens a database with only the first n migrations, like an old commander (n at most 12). Not for
// parallel tests.
func openAtVersion(path string, n int) (*Store, error) {
	first, later := migrations, laterMigrations
	defer func() { migrations, laterMigrations = first, later }()
	migrations, laterMigrations = first[:n], nil
	return OpenFile(path)
}

// Review 2 (PoC MigrateV2ToV3 and V1ToV3): migrated bans have no sources, retired_servers exists; only a v1 database
// gets a backup.
func TestMigrationsToTheCurrentVersion(t *testing.T) {
	check := func(t *testing.T, path string, wantBackup bool) {
		s, err := OpenFile(path)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		var v, withSources, rt int
		s.DB.QueryRow(`SELECT MAX(version) FROM schema_version`).Scan(&v)
		s.DB.QueryRow(`SELECT COUNT(*) FROM bans WHERE sources IS NOT NULL`).Scan(&withSources)
		if err := s.DB.QueryRow(`SELECT COUNT(*) FROM retired_servers`).Scan(&rt); err != nil {
			t.Fatal(err)
		}
		if v != migrationCount() || withSources != 0 {
			t.Fatalf("version %d, bans with sources %d", v, withSources)
		}
		fi, err := os.Stat(path + ".pre-rbac")
		if wantBackup != (err == nil) || err == nil && fi.Mode().Perm() != 0o600 {
			t.Fatalf("backup: %v %v", fi, err)
		}
	}
	t.Run("v2", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "panel.db")
		s, err := openAtVersion(path, 2)
		if err != nil {
			t.Fatal(err)
		}
		s.DB.Exec(`INSERT INTO bans(name,hwid,reason,server_id,created_at,reach) VALUES('A','h1','r','home','2026-01-01T00:00:00Z','server')`)
		s.Close()
		check(t, path, false)
	})
	t.Run("v1", func(t *testing.T) { check(t, v1Database(t), true) })
}

// Migration 5 adds the creator of an invite and revokes the pending invites
// (their creator is unknown); used and already revoked ones stay as they were.
func TestMigration5RevokesPendingInvites(t *testing.T) {
	path := filepath.Join(t.TempDir(), "panel.db")
	s, err := openAtVersion(path, 4)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO invites(user_id,token_hash,created_at,expires_at) VALUES('u1','pending','2026-01-01T00:00:00Z','2099-01-01T00:00:00Z')`,
		`INSERT INTO invites(user_id,token_hash,created_at,expires_at,used_at) VALUES('u2','used','2026-01-01T00:00:00Z','2099-01-01T00:00:00Z','2026-01-02T00:00:00Z')`,
	} {
		if _, err := s.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	s.Close()
	s, err = OpenFile(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var revoked, usedRevoked int
	s.DB.QueryRow(`SELECT COUNT(*) FROM invites WHERE token_hash='pending' AND revoked_at IS NOT NULL AND created_by_id=''`).Scan(&revoked)
	s.DB.QueryRow(`SELECT COUNT(*) FROM invites WHERE token_hash='used' AND revoked_at IS NOT NULL`).Scan(&usedRevoked)
	if revoked != 1 || usedRevoked != 0 {
		t.Fatalf("pending revoked %d, used revoked %d", revoked, usedRevoked)
	}
}

// Migration 8 backfills users.ever_granted on the side of keeping: a provider account with a direct binding or
// with stored groups counts as granted, one with neither as waiting; local accounts are not touched.
func TestMigration8BackfillsEverGranted(t *testing.T) {
	path := filepath.Join(t.TempDir(), "panel.db")
	s, err := openAtVersion(path, 7)
	if err != nil {
		t.Fatal(err)
	}
	add := func(id, groups string, direct bool) {
		if _, err := s.DB.Exec(`INSERT INTO users(id,username,display_name,password_hash,provider,external_id,created_at) VALUES(?,?,?,'','kc',?,'2026-01-01T00:00:00Z')`, id, id, id, id); err != nil {
			t.Fatal(err)
		}
		if _, err := s.DB.Exec(`INSERT INTO identities(user_id,provider_id,groups,last_ok_at,valid_until) VALUES(?,'kc',?,'','')`, id, groups); err != nil {
			t.Fatal(err)
		}
		if direct {
			s.DB.Exec(`INSERT INTO bindings(role_id,subject,scope_kind,scope_values,created_at) VALUES('viewer',?,'all','[]','2026-01-01T00:00:00Z')`, "user:"+id)
		}
	}
	add("direct", "[]", true)
	add("grouped", `["group:kc:ops"]`, false)
	add("waiting", "[]", false)
	s.Close()
	s, err = OpenFile(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for id, want := range map[string]int{"direct": 1, "grouped": 1, "waiting": 0} {
		var got int
		if err := s.DB.QueryRow(`SELECT ever_granted FROM users WHERE id=?`, id).Scan(&got); err != nil || got != want {
			t.Errorf("%s: ever_granted %d (want %d) %v", id, got, want, err)
		}
	}
}

// TestMigration9OnAPopulatedVersion8Database: sessions, roles and users from before the second factor keep working with
// the new columns' defaults (full stage, no second factor, no requirement).
func TestMigration9OnAPopulatedVersion8Database(t *testing.T) {
	path := filepath.Join(t.TempDir(), "panel.db")
	db, err := rawSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	must := func(q string, a ...any) {
		t.Helper()
		if _, err := db.Exec(q, a...); err != nil {
			t.Fatal(err)
		}
	}
	must(`CREATE TABLE schema_version (version INTEGER NOT NULL)`)
	for i := 0; i < 8; i++ {
		must(migrations[i])
		must(`INSERT INTO schema_version(version) VALUES (?)`, i+1)
	}
	must(`INSERT INTO users(id,username,created_at) VALUES('u_1','ann','2026-01-01T00:00:00Z')`)
	must(`INSERT INTO roles(id,name,permissions,created_at) VALUES('r_1','Staff','[]','2026-01-01T00:00:00Z')`)
	for _, h := range []string{"x", "y", "z"} { // several rows: the session ids must differ (review of PR #54, minor 12)
		must(`INSERT INTO auth_sessions(token_hash,created_at,expires_at,user_id) VALUES(?,'2026-01-01T00:00:00Z','2099-01-01T00:00:00Z','u_1')`, h)
	}
	db.Close()
	s, err := OpenFile(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var stage, sid, method string
	var pk, req int
	if err := s.DB.QueryRow(`SELECT stage,sid,method FROM auth_sessions WHERE token_hash='x'`).Scan(&stage, &sid, &method); err != nil || stage != "full" || len(sid) != 16 || method != "password" {
		t.Errorf("session: %q %q %q %v", stage, sid, method, err)
	}
	var distinct int
	var reauth string
	s.DB.QueryRow(`SELECT COUNT(DISTINCT sid) FROM auth_sessions`).Scan(&distinct)
	s.DB.QueryRow(`SELECT reauth_at FROM auth_sessions WHERE token_hash='x'`).Scan(&reauth)
	if distinct != 3 || reauth != "" {
		t.Errorf("%d distinct session ids of 3, reauth_at %q", distinct, reauth)
	}
	s.DB.QueryRow(`SELECT passkey_login FROM users`).Scan(&pk)
	s.DB.QueryRow(`SELECT require_two_factor FROM roles`).Scan(&req)
	if pk != 0 || req != 0 {
		t.Errorf("defaults: passkey_login %d, require_two_factor %d", pk, req)
	}
	for _, tbl := range []string{"totp", "recovery_codes", "passkeys", "api_tokens"} {
		if _, err := s.DB.Exec(`SELECT 1 FROM ` + tbl + ` LIMIT 1`); err != nil {
			t.Errorf("table %s: %v", tbl, err)
		}
	}
}

// Migration 14 only adds the column: the clear RCON passwords wait for the key (fleet.SealPasswords). A program that
// knows 13 migrations refuses the database afterwards.
func TestMigration14KeepsTheClearPasswordsForTheSealing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "panel.db")
	later := laterMigrations
	defer func() { laterMigrations = later }()
	laterMigrations = later[:1]
	s, err := OpenFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(`INSERT INTO servers(id,name,host,rcon_port,password,created_at) VALUES('a','A','h',1,'clear','t')`); err != nil {
		t.Fatal(err)
	}
	s.Close()
	laterMigrations = later
	if s, err = OpenFile(path); err != nil {
		t.Fatal(err)
	}
	var clear, sealed string
	err = s.DB.QueryRow(`SELECT password,password_enc FROM servers`).Scan(&clear, &sealed)
	_, pending, _ := s.SettingErr(oldPasswords)
	var mode int
	s.DB.QueryRow(`PRAGMA secure_delete`).Scan(&mode)
	s.Close()
	if err != nil || clear != "clear" || sealed != "" || !pending || mode != 2 {
		t.Fatalf("password %q, password_enc %q, clean-up pending %v, secure_delete %d, %v", clear, sealed, pending, mode, err)
	}
	laterMigrations = later[:1]
	if s, err = OpenFile(path); err == nil {
		s.Close()
		t.Fatal("a program without migration 14 opened the database")
	}
}

// A new database has no clear passwords to clean up; one that was in use may hold those of deleted servers.
func TestTheCleanUpIsDueOnlyInAUsedDatabase(t *testing.T) {
	later := laterMigrations
	defer func() { laterMigrations = later }()
	for q, want := range map[string]bool{
		``: false,
		`INSERT INTO users(id,username,created_at) VALUES('u','admin','t')`:                                 true,
		`INSERT INTO servers(id,name,host,rcon_port,password,created_at) VALUES('a','A','h',1,'clear','t')`: true,
	} {
		path := filepath.Join(t.TempDir(), "panel.db")
		laterMigrations = later[:1]
		s, err := OpenFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
		s.Close()
		laterMigrations = later
		if s, err = OpenFile(path); err != nil {
			t.Fatal(err)
		}
		if _, pending, err := s.SettingErr(oldPasswords); err != nil || pending != want {
			t.Errorf("after %q: pending %v, want %v (%v)", q, pending, want, err)
		}
		s.Close()
	}
}
