// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package store

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
)

// Guard of the second security review of PR #55 (green on b2ed772 too): migration 12 on a populated version-11 database.
func TestMigration12OnPopulatedV11(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "panel.db")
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
	for i := 0; i < 11; i++ {
		must(migrations[i])
		must(`INSERT INTO schema_version(version) VALUES (?)`, i+1)
	}
	for i := 0; i < 5000; i++ {
		left := any(nil)
		if i%3 != 0 {
			left = fmt.Sprintf("2026-01-%02dT00:00:00Z", i%28+1)
		}
		must(`INSERT INTO player_sessions(server_id,player_id,name,team,ip,hwid,uuid,steam_id,joined_at,left_at) VALUES('s','p','n','t','1.2.3.4','h','u','s','2026-01-01T00:00:00Z',?)`, left)
	}
	db.Close()
	st, err := OpenFile(path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer st.Close()
	var v, n, idx int
	st.DB.QueryRow(`SELECT MAX(version) FROM schema_version`).Scan(&v)
	st.DB.QueryRow(`SELECT COUNT(*) FROM player_sessions`).Scan(&n)
	st.DB.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name='player_sessions_left'`).Scan(&idx)
	t.Logf("version=%d rows=%d index=%d", v, n, idx)
	if v != migrationCount() || n != 5000 || idx != 1 {
		t.Fatal("migration 12 failed")
	}
	// a second open does not run it again
	st.Close()
	st2, err := OpenFile(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	st2.Close()
}

// Migration 13 on a populated version-12 database: the two indexes are there and nothing else changed.
func TestMigration13AddsTheIndexes(t *testing.T) {
	t.Parallel()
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
	for i, m := range migrations {
		must(m)
		must(`INSERT INTO schema_version(version) VALUES (?)`, i+1)
	}
	for i := range 100 {
		must(`INSERT INTO player_sessions(server_id,player_id,name,hwid,joined_at) VALUES('s','p',?,?,'2026-01-01T00:00:00Z')`, fmt.Sprint("n", i), []string{"", "HW"}[i%2])
		must(`INSERT INTO modlog(server_id,day,ts,kind,text) VALUES('s','2026-01-01','2026-01-01T00:00:00Z','chat','hi')`)
	}
	db.Close()
	st, err := OpenFile(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for q, want := range map[string]int{
		`SELECT MAX(version) FROM schema_version`:          migrationCount(),
		`SELECT COUNT(*) FROM player_sessions`:             100,
		`SELECT COUNT(DISTINCT name) FROM player_sessions`: 100,
		`SELECT COUNT(*) FROM modlog`:                      100,
		`SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name IN ('modlog_ts','player_sessions_hwid')`: 2,
	} {
		var n int
		if err := st.DB.QueryRow(q).Scan(&n); err != nil || n != want {
			t.Errorf("%s: %d, want %d (%v)", q, n, want, err)
		}
	}
}
