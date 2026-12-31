// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package history

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/gamelog"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

// A name with a capital letter outside ASCII is found whatever case the query has, on both databases: lower() of
// the database folds ASCII only, whether the row is new or was stored long ago.
func TestSearchFindsNamesOutsideASCII(t *testing.T) {
	st, err := storetest.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	r, _ := New(st)
	defer r.Close()
	for i, n := range []string{"Иван", "Ärger", "Zoë", "ÉCOLE"} {
		r.Track("s1", gamelog.Event{Kind: gamelog.KindEnter, PlayerID: string(rune('1' + i)), Name: n, IP: "1.1.1.1"}, time.Now())
	}
	// a row written before this change: straight into the table
	if _, err := st.DB.Exec(`INSERT INTO player_sessions(server_id,player_id,name,team,ip,hwid,uuid,steam_id,joined_at) VALUES('s2','9','Ольга','','2.2.2.2','','','',?)`, store.Time(time.Now().Add(-time.Hour))); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"Иван", "иван", "ИВАН", "Ärger", "ärger", "ÄRGER", "Zoë", "zoë", "ZOË", "école", "École", "ольга", "ОЛЬГА"} {
		_, n, err := r.SearchAll(q, 10, 0)
		if err != nil {
			t.Fatal(err)
		}
		if n != 1 {
			t.Errorf("search %q finds %d rows, want 1", q, n)
		}
	}
	if _, n, _ := r.SearchAll("ва", 10, 0); n != 1 { // a part of a name
		t.Errorf("part of a name: %d", n)
	}
	if _, n, _ := r.SearchAll("Иванов", 10, 0); n != 0 {
		t.Errorf("a name that is not there: %d", n)
	}
}

// The folded search pages like the other one and keeps the rights of the caller: only the servers she may see, and
// identifiers matched only where she may read them.
func TestSearchOutsideASCIIPagesAndKeepsTheRights(t *testing.T) {
	st, err := storetest.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	r, _ := New(st)
	defer r.Close()
	t0 := time.Now().Add(-time.Hour)
	for i := 0; i < 5; i++ {
		r.Track("s1", gamelog.Event{Kind: gamelog.KindEnter, PlayerID: fmt.Sprint(i + 1), Name: fmt.Sprintf("Žan%d", i)}, t0.Add(time.Duration(i)*time.Minute))
	}
	r.Track("s2", gamelog.Event{Kind: gamelog.KindEnter, PlayerID: "7", Name: "Žan-hidden"}, t0)
	rows, total, err := r.Find(context.Background(), Query{Q: "ŽAN", Limit: 2, Offset: 1, Allowed: []string{"s1"}})
	if err != nil {
		t.Fatal(err)
	}
	if total != 5 || len(rows) != 2 || rows[0].Name != "Žan3" || rows[1].Name != "Žan2" {
		t.Errorf("total %d rows %+v", total, rows)
	}
	if _, total, _ = r.Find(context.Background(), Query{Q: "žan", Allowed: []string{"s1", "s2"}}); total != 6 {
		t.Errorf("both servers: %d", total)
	}
	// an identifier is matched only where the caller reads identifiers: "é" names nobody, but the hwid has one
	r.Track("s1", gamelog.Event{Kind: gamelog.KindHWID, PlayerID: "1", HWID: "HW-é-1"}, t0)
	if _, n, _ := r.Find(context.Background(), Query{Q: "hw-É", Allowed: []string{"s1"}}); n != 0 {
		t.Errorf("an identifier was matched for a caller without the right: %d", n)
	}
	if _, n, _ := r.Find(context.Background(), Query{Q: "hw-É", Allowed: []string{"s1"}, Identifiers: []string{"s1"}}); n != 1 {
		t.Errorf("an identifier was not matched for a caller with the right: %d", n)
	}
}

// 20,000 sessions: the search with a letter outside ASCII must stay quick (measured with 100,000: 27 ms on SQLite
// without -race; -race on a small CI machine is more than a hundred times slower).
func TestFoldedSearchSpeed(t *testing.T) {
	if testing.Short() {
		t.Skip("big table")
	}
	st, err := storetest.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	r, _ := New(st)
	defer r.Close()
	tx, _ := st.DB.Begin()
	ins, _ := tx.Prepare(`INSERT INTO player_sessions(server_id,player_id,name,team,ip,hwid,uuid,steam_id,joined_at) VALUES(?,?,?,?,?,?,?,?,?)`)
	base := time.Now().Add(-1000 * time.Hour)
	for i := 0; i < 20000; i++ {
		name := fmt.Sprintf("Player%d", i)
		if i%200 == 0 {
			name = fmt.Sprintf("Müller%d", i)
		}
		if _, err := ins.Exec(fmt.Sprintf("s%d", i%5), fmt.Sprint(i%64), name, "GDI", "10.0.0.1", fmt.Sprintf("HWID-%032d", i), fmt.Sprintf("UUID-%032d", i), "", store.Time(base.Add(time.Duration(i)*time.Second))); err != nil {
			t.Fatal(err)
		}
	}
	ins.Close()
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	t0 := time.Now()
	rows, total, err := r.Find(context.Background(), Query{Q: "MÜLLER", Limit: 50, Unrestricted: true})
	took := time.Since(t0)
	t.Logf("20000 sessions, search outside ASCII: %d matches, %d rows, %v", total, len(rows), took)
	if err != nil || total != 100 || len(rows) != 50 {
		t.Fatalf("total %d rows %d err %v", total, len(rows), err)
	}
	if took > 5*time.Second {
		t.Errorf("took %v", took)
	}
}
