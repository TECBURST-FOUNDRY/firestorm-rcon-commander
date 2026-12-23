// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package store

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
)

// Migration 11 on a populated version-10 database: what exists is owned by the UI, nothing is lost.
func TestMigration11MarksExistingObjectsAsUIOwned(t *testing.T) {
	t.Parallel()
	if len(migrations) != 12 { // the first twelve; later ones are in laterMigrations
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
	for i := 0; i < 10; i++ {
		must(migrations[i])
		must(`INSERT INTO schema_version(version) VALUES (?)`, i+1)
	}
	must(`INSERT INTO roles(id,name,permissions,created_at) VALUES('r_1','Mods','[]','t')`)
	must(`INSERT INTO bindings(role_id,subject,scope_kind,scope_values,created_at) VALUES('r_1','user:u','all','[]','t')`)
	must(`INSERT INTO providers(id,kind,name,config,created_at,updated_at) VALUES('kc','oidc','KC','{}','t','t')`)
	must(`INSERT INTO servers(id,name,host,rcon_port,tags,created_at) VALUES('s1','S','h',1,'["eu"]','t')`)
	db.Close()

	st, err := OpenFile(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for _, q := range []string{
		`SELECT managed_by FROM roles WHERE id='r_1'`,
		`SELECT managed_by FROM bindings`,
		`SELECT managed_by FROM providers WHERE id='kc'`,
	} {
		var v string
		if err := st.DB.QueryRow(q).Scan(&v); err != nil || v != "" {
			t.Fatalf("%s: %q %v", q, v, err)
		}
	}
	var tm int
	var tags string
	st.DB.QueryRow(`SELECT tags_managed,tags FROM servers WHERE id='s1'`).Scan(&tm, &tags)
	if tm != 0 || tags != `["eu"]` {
		t.Fatalf("%d %s", tm, tags)
	}
}

// The daily retention purge selects finished sessions by left_at: it uses an index, not a scan.
func TestRetentionPurgeUsesAnIndex(t *testing.T) {
	t.Parallel()
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	rows, err := st.DB.Query(`EXPLAIN QUERY PLAN UPDATE player_sessions SET ip='' WHERE left_at IS NOT NULL AND left_at < ? AND (ip<>'' OR hwid<>'')`, "2026-01-01T00:00:00Z")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	plan := ""
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan += detail + "\n"
	}
	if !strings.Contains(plan, "player_sessions_left") {
		t.Fatalf("plan: %s", plan)
	}
}
