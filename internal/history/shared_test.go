// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package history

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

func sharedRig(t *testing.T) (*Recorder, func(server, name, hwid string, ago time.Duration)) {
	st, err := storetest.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r, _ := New(st)
	t.Cleanup(func() { r.Close(); st.Close() })
	return r, func(server, name, hwid string, ago time.Duration) {
		if _, err := st.DB.Exec(`INSERT INTO player_sessions(server_id,player_id,name,team,ip,hwid,uuid,steam_id,joined_at) VALUES(?,'9',?,'','2.2.2.2',?,'','',?)`,
			server, name, hwid, store.Time(time.Now().Add(-ago))); err != nil {
			t.Fatal(err)
		}
	}
}

func namesOf(rows []Session) string {
	var n []string
	for _, s := range rows {
		n = append(n, s.ServerID+":"+s.Name)
	}
	return strings.Join(n, " ")
}

func TestSharedHardware(t *testing.T) {
	r, add := sharedRig(t)
	add("s1", "Joe", "HW-A", 5*time.Hour)
	add("s1", "Joe", "HW-A", 4*time.Hour) // the newest visit of a name on a server is enough
	add("s2", "Smurf", "hw-a", 3*time.Hour)
	add("s1", "Anna", "HW-B", 2*time.Hour)
	add("s1", "ANNA", "HW-B", 2*time.Hour) // the same name
	add("s1", "One", "HW-C", 90*time.Minute)
	add("s1", "Two", "HW-C", time.Hour)
	add("s1", "NoId", "", time.Hour) // unknown hardware is not one computer
	add("s1", "NoId2", "", time.Hour)
	both := []string{"s1", "s2"}
	for name, c := range map[string]struct {
		q     SharedQuery
		want  string
		total int
	}{
		"all, last seen first":           {SharedQuery{All: true, Allowed: both}, "s1:Two s1:One s2:Smurf s1:Joe", 2},
		"second page":                    {SharedQuery{All: true, Allowed: both, Limit: 1, Offset: 1}, "s2:Smurf s1:Joe", 2},
		"past the end":                   {SharedQuery{All: true, Allowed: both, Offset: 9}, "", 2},
		"a name on a server not allowed": {SharedQuery{All: true, Allowed: []string{"s1"}}, "s1:Two s1:One", 1},
		"no server":                      {SharedQuery{All: true}, "", 0},
		"chosen computers, any case":     {SharedQuery{HWIDs: []string{"Hw-A", "HW-B"}, Allowed: both}, "s2:Smurf s1:Joe", 1},
		"no computer is not every":       {SharedQuery{Allowed: both}, "", 0},
	} {
		rows, total, err := r.SharedHardware(t.Context(), c.q)
		if err != nil || namesOf(rows) != c.want || total != c.total {
			t.Errorf("%s: %q %d %v, want %q %d", name, namesOf(rows), total, err, c.want, c.total)
		}
	}
}

// A player can send a hardware id of any length. It is stored and found like any other (a btree index of PostgreSQL would
// refuse the row; the letters are random, because a text that compresses well passes there).
func TestSharedHardwareWithAVeryLongID(t *testing.T) {
	r, add := sharedRig(t)
	raw := make([]byte, 16<<10)
	rand.Read(raw)
	long := hex.EncodeToString(raw)
	add("s1", "Joe", long, 2*time.Hour)
	add("s1", "Smurf", strings.ToUpper(long), time.Hour)
	for name, q := range map[string]SharedQuery{"all": {All: true}, "by id": {HWIDs: []string{long}}} {
		q.Allowed = []string{"s1"}
		if rows, total, err := r.SharedHardware(t.Context(), q); err != nil || total != 1 || namesOf(rows) != "s1:Smurf s1:Joe" {
			t.Errorf("%s: %q %d %v", name, namesOf(rows), total, err)
		}
	}
}

// planOf is the query plan of a statement as the database prints it. PostgreSQL chooses by the size of the table, so it
// gets a large history first, which goes away with the transaction: the plan is the one it takes in use.
func planOf(t *testing.T, st *store.Store, q string, args ...any) string {
	t.Helper()
	tx, err := st.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	explain := `EXPLAIN QUERY PLAN `
	if st.Postgres() {
		explain = `EXPLAIN `
		ago := func(col string) string {
			return `to_char(timestamp '2026-12-20' - ` + col + ` * interval '1 minute', 'YYYY-MM-DD"T"HH24:MI:SS"Z"')`
		}
		for _, q := range []string{
			`INSERT INTO player_sessions(server_id,player_id,name,hwid,joined_at,left_at)
				SELECT 's'||i%5, '1', 'player'||i%30000, 'HW'||i%20000, ` + ago(`i`) + `, ` + ago(`i`) + ` FROM generate_series(1,200000) AS i`,
			`INSERT INTO modlog(server_id,day,ts,kind,text)
				SELECT 's'||i%5, '2026-12-20', ` + ago(`i`) + `, 'chat', 'a line of the chat' FROM generate_series(1,200000) AS i`,
			`ANALYZE player_sessions`, `ANALYZE modlog`,
		} {
			if _, err := tx.Exec(q); err != nil {
				t.Fatal(err)
			}
		}
	}
	rows, err := tx.Query(explain+q, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	plan := ""
	for rows.Next() {
		var id, parent, unused int
		var line string
		if st.Postgres() {
			err = rows.Scan(&line)
		} else {
			err = rows.Scan(&id, &parent, &unused, &line)
		}
		if err != nil {
			t.Fatal(err)
		}
		plan += line + "\n"
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return plan
}

// Computers are found through the index of the hardware ids. On SQLite the index alone picks the sessions, for the list
// of all computers too; PostgreSQL's index holds only the ids, so that list reads the table there.
func TestSharedHardwareUsesTheIndex(t *testing.T) {
	r, _ := sharedRig(t)
	want := "COVERING INDEX player_sessions_hwid"
	if r.db.Postgres() {
		want = "player_sessions_hwid"
	}
	ids, servers := `["a","b"]`, `["s1","s2"]`
	count, page, newest := sharedSQL(r.db, false)
	plans := map[string]string{
		"count of some":  planOf(t, r.db, count, servers, ids),
		"page of some":   planOf(t, r.db, page, servers, ids, 50, 0),
		"their sessions": planOf(t, r.db, newest, servers, ids, 100),
	}
	if !r.db.Postgres() {
		count, page, _ = sharedSQL(r.db, true)
		plans["count of all"] = planOf(t, r.db, count, servers)
		plans["page of all"] = planOf(t, r.db, page, servers, 50, 0)
	}
	for name, plan := range plans {
		if !strings.Contains(plan, want) {
			t.Errorf("%s:\n%s", name, plan)
		}
	}
}

// The list may read the whole history a few times, not once per computer. Measured against one plain pass over the same
// table, not against the clock: the race detector makes the database many times slower.
func TestSharedHardwareSpeed(t *testing.T) {
	r, _ := sharedRig(t)
	const n = 20_000
	tx, err := r.db.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for lo := 0; lo < n; lo += 1000 {
		var q strings.Builder
		q.WriteString(`INSERT INTO player_sessions(server_id,player_id,name,team,ip,hwid,uuid,steam_id,joined_at) VALUES `)
		var args []any
		for i := lo; i < lo+1000; i++ {
			if i > lo {
				q.WriteByte(',')
			}
			q.WriteString(`(?,'1',?,'','1.1.1.1',?,'','',?)`)
			args = append(args, fmt.Sprint("s", i%5), fmt.Sprint("player", i%6_000), fmt.Sprintf("HWID%033d", i%4_000), store.Time(now.Add(-time.Duration(i)*time.Second)))
		}
		if _, err := tx.Exec(q.String(), args...); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	var names int
	if err := r.db.DB.QueryRow(`SELECT COUNT(DISTINCT lower(name)) FROM player_sessions WHERE hwid<>''`).Scan(&names); err != nil {
		t.Fatal(err)
	}
	pass := time.Since(start)
	start = time.Now()
	rows, total, err := r.SharedHardware(t.Context(), SharedQuery{All: true, Allowed: []string{"s0", "s1", "s2", "s3", "s4"}})
	took := time.Since(start)
	t.Logf("%d rows, %d computers, %d shown: %v, one pass %v", n, total, len(rows), took, pass)
	if err != nil || total == 0 || !slices.IsSortedFunc(rows, func(a, b Session) int { return b.JoinedAt.Compare(a.JoinedAt) }) {
		t.Fatalf("%d %v", total, err)
	}
	if took > 60*pass { // about 10 passes; once per computer would be thousands
		t.Fatalf("took %v, one pass takes %v", took, pass)
	}
}
