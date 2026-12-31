// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package store

import (
	"database/sql"
	"path/filepath"
	"testing"
)

// R2: migration 10 on a populated version-9 database (sessions with stage/sid/method/fresh_at, factors).
func TestR2Migration10OnAPopulatedVersion9Database(t *testing.T) {
	if len(migrations) < 10 {
		t.Fatalf("%d migrations", len(migrations))
	}
	path := filepath.Join(t.TempDir(), "panel.db")
	db, err := sql.Open("sqlite", "file:"+path)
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
	for i := 0; i < 9; i++ {
		must(migrations[i])
		must(`INSERT INTO schema_version(version) VALUES (?)`, i+1)
	}
	must(`INSERT INTO users(id,username,created_at) VALUES('u_1','ann','2026-01-01T00:00:00Z')`)
	must(`INSERT INTO auth_sessions(token_hash,created_at,expires_at,user_id,stage,fresh_at,sid,method) VALUES('h1','2026-01-01T00:00:00Z','2099-01-01T00:00:00Z','u_1','full','2026-12-20T10:00:00Z','aaaaaaaaaaaaaaaa','password+totp')`)
	must(`INSERT INTO auth_sessions(token_hash,created_at,expires_at,user_id,stage,fresh_at,sid,method) VALUES('h2','2026-01-01T00:00:00Z','2099-01-01T00:00:00Z','u_1','enrol','','bbbbbbbbbbbbbbbb','password')`)
	must(`INSERT INTO totp(user_id,secret_enc,confirmed,last_step,created_at) VALUES('u_1','enc',1,123,'2026-01-01T00:00:00Z')`)
	must(`INSERT INTO passkeys(user_id,name,credential_id,credential,created_at) VALUES('u_1','k','cid','{}','2026-01-01T00:00:00Z')`)
	db.Close()
	s, err := OpenFile(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var v int
	s.DB.QueryRow(`SELECT MAX(version) FROM schema_version`).Scan(&v)
	var fresh, reauth, stage, sid, method string
	if err := s.DB.QueryRow(`SELECT fresh_at,reauth_at,stage,sid,method FROM auth_sessions WHERE token_hash='h1'`).Scan(&fresh, &reauth, &stage, &sid, &method); err != nil {
		t.Fatal(err)
	}
	var n, last int
	s.DB.QueryRow(`SELECT COUNT(*) FROM auth_sessions`).Scan(&n)
	s.DB.QueryRow(`SELECT last_step FROM totp`).Scan(&last)
	t.Logf("version %d; h1 fresh_at=%q reauth_at=%q stage=%q sid=%q method=%q; sessions %d; totp last_step %d", v, fresh, reauth, stage, sid, method, n, last)
	if v != migrationCount() || fresh != "2026-12-20T10:00:00Z" || reauth != "" || stage != "full" || n != 2 || last != 123 {
		t.Error("migration 10 changed data")
	}
	// reopening is a no-op
	s.Close()
	s2, err := OpenFile(path)
	if err != nil {
		t.Fatal(err)
	}
	s2.Close()
}
