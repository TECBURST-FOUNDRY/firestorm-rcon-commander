// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package store_test

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

var schemaSeq atomic.Int64

// openPG opens a fresh schema of the test database; the test is skipped without PANEL_TEST_DATABASE_URL.
func openPG(t *testing.T) *store.Store {
	t.Helper()
	url := storetest.PostgresURL()
	if url == "" {
		t.Skip("PostgreSQL only: set PANEL_TEST_DATABASE_URL")
	}
	name := fmt.Sprintf("pgt%d_%d", os.Getpid(), schemaSeq.Add(1))
	st, err := store.OpenPostgres(context.Background(), store.PostgresOptions{URL: url, Schema: name, MaxConns: 4, IdleTime: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		st.Close()
		store.DropSchemas(context.Background(), url, []string{name})
	})
	return st
}

type column struct{ typ, nullable string }

// schemaOf reads tables, columns and unique constraints of the open database through its own catalogue.
func tablesOf(t *testing.T, db *sql.DB, pg bool) (cols map[string]column, uniques map[string]bool) {
	t.Helper()
	cols, uniques = map[string]column{}, map[string]bool{}
	norm := func(typ string) string {
		switch strings.ToLower(typ) {
		case "integer", "bigint", "int8":
			return "int"
		case "text":
			return "text"
		}
		return strings.ToLower(typ)
	}
	if pg {
		rows, err := db.Query(`SELECT table_name, column_name, data_type, is_nullable FROM information_schema.columns WHERE table_schema = current_schema() AND table_name <> 'schema_version'`)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var tb, c, ty, nl string
			rows.Scan(&tb, &c, &ty, &nl)
			cols[tb+"."+c] = column{norm(ty), nl}
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		rows.Close()
		rows, err = db.Query(`SELECT t.relname, string_agg(a.attname, ',' ORDER BY k.ord) FROM pg_index i
			JOIN pg_class t ON t.oid = i.indrelid JOIN pg_namespace n ON n.oid = t.relnamespace
			CROSS JOIN LATERAL unnest(i.indkey) WITH ORDINALITY AS k(attnum, ord)
			JOIN pg_attribute a ON a.attrelid = t.oid AND a.attnum = k.attnum
			WHERE i.indisunique AND n.nspname = current_schema() AND t.relname <> 'schema_version' GROUP BY t.relname, i.indexrelid, i.indpred IS NOT NULL`)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var tb, cs string
			rows.Scan(&tb, &cs)
			uniques[tb+"("+cs+")"] = true
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		rows.Close()
		return
	}
	var tables []string
	rows, err := db.Query(`SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' AND name <> 'schema_version'`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var n string
		rows.Scan(&n)
		tables = append(tables, n)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	rows.Close()
	for _, tb := range tables {
		rows, err := db.Query(`SELECT name, type, "notnull", pk FROM pragma_table_info(?)`, tb)
		if err != nil {
			t.Fatal(err)
		}
		var pk []string
		for rows.Next() {
			var n, ty string
			var nn, p int
			rows.Scan(&n, &ty, &nn, &p)
			nl := "YES"
			if nn == 1 || p > 0 {
				nl = "NO"
			}
			cols[tb+"."+n] = column{norm(ty), nl}
			if p > 0 {
				pk = append(pk, n)
			}
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		rows.Close()
		if len(pk) > 0 {
			uniques[tb+"("+strings.Join(pk, ",")+")"] = true
		}
		irows, err := db.Query(`SELECT name FROM pragma_index_list(?) WHERE "unique"=1`, tb)
		if err != nil {
			t.Fatal(err)
		}
		var idx []string
		for irows.Next() {
			var n string
			irows.Scan(&n)
			idx = append(idx, n)
		}
		if err := irows.Err(); err != nil {
			t.Fatal(err)
		}
		irows.Close()
		for _, ix := range idx {
			crows, err := db.Query(`SELECT name FROM pragma_index_info(?) ORDER BY seqno`, ix)
			if err != nil {
				t.Fatal(err)
			}
			var cs []string
			for crows.Next() {
				var n string
				crows.Scan(&n)
				cs = append(cs, n)
			}
			if err := crows.Err(); err != nil {
				t.Fatal(err)
			}
			crows.Close()
			uniques[tb+"("+strings.Join(cs, ",")+")"] = true
		}
	}
	return
}

// The PostgreSQL baseline is SQLite's schema: the same tables, columns (type class and NOT NULL) and unique
// constraints, and the same columns compare case-insensitively.
func TestSchemasMatch(t *testing.T) {
	pgs := openPG(t)
	sq, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer sq.Close()
	pc, pu := tablesOf(t, pgs.DB, true)
	sc, su := tablesOf(t, sq.DB, false)
	for k, v := range sc {
		if pc[k] != v {
			t.Errorf("column %s: SQLite %+v, PostgreSQL %+v", k, v, pc[k])
		}
	}
	for k, v := range pc {
		if _, ok := sc[k]; !ok {
			t.Errorf("column %s exists on PostgreSQL only (%+v)", k, v)
		}
	}
	for k := range su {
		if !pu[k] {
			t.Errorf("unique constraint %s is missing on PostgreSQL", k)
		}
	}
	for k := range pu {
		if !su[k] {
			t.Errorf("unique constraint %s exists on PostgreSQL only", k)
		}
	}
	if len(sc) < 100 || len(su) < 10 {
		t.Fatalf("the comparison read too little: %d columns, %d unique constraints", len(sc), len(su))
	}

	// the columns SQLite compares with NOCASE are the ones with the collation "nocase" here
	var want []string
	rows, _ := sq.DB.Query(`SELECT name, sql FROM sqlite_master WHERE type='table' AND sql LIKE '%NOCASE%'`)
	re := regexp.MustCompile(`(?m)^\s*(\w+) TEXT [^,\n]*COLLATE NOCASE`)
	for rows.Next() {
		var n, s string
		rows.Scan(&n, &s)
		for _, m := range re.FindAllStringSubmatch(s, -1) {
			want = append(want, n+"."+m[1])
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	rows.Close()
	var got []string
	rows, err = pgs.DB.Query(`SELECT table_name, column_name FROM information_schema.columns WHERE table_schema = current_schema() AND collation_name = 'nocase'`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var a, b string
		rows.Scan(&a, &b)
		got = append(got, a+"."+b)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	rows.Close()
	sort.Strings(want)
	sort.Strings(got)
	if strings.Join(want, " ") != strings.Join(got, " ") || len(want) < 4 {
		t.Fatalf("case-insensitive columns: SQLite %v, PostgreSQL %v", want, got)
	}
	// every other text column is in byte order
	var n int
	if err := pgs.DB.QueryRow(`SELECT COUNT(*) FROM information_schema.columns WHERE table_schema = current_schema() AND data_type = 'text' AND table_name <> 'schema_version' AND collation_name IS DISTINCT FROM 'nocase' AND collation_name IS DISTINCT FROM 'C'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("%d text columns are not COLLATE \"C\": %v", n, err)
	}
}

// The reading half of the schema comparison runs without PostgreSQL too.
func TestSchemaReaderSeesSQLite(t *testing.T) {
	sq, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer sq.Close()
	cols, uniques := tablesOf(t, sq.DB, false)
	if len(cols) < 100 || len(uniques) < 10 || cols["users.username"].nullable != "NO" || !uniques["users(username)"] || !uniques["bans(id)"] {
		t.Fatalf("%d columns, %d unique constraints: %v", len(cols), len(uniques), uniques)
	}
}

// The login lookup relies on the column's collation without naming it.
func TestNocaseColumnsCompareCaseInsensitively(t *testing.T) {
	st := openPG(t)
	if _, err := st.DB.Exec(`INSERT INTO users(id,username,created_at) VALUES('u_1','Admin','x')`); err != nil {
		t.Fatal(err)
	}
	var id string
	if err := st.DB.QueryRow(`SELECT id FROM users WHERE username=?`, "aDMIN").Scan(&id); err != nil || id != "u_1" {
		t.Fatalf("lookup by another case: %q %v", id, err)
	}
	_, err := st.DB.Exec(`INSERT INTO users(id,username,created_at) VALUES('u_2','ADMIN','x')`)
	if err == nil || !store.IsUnique(err) {
		t.Fatalf("a name differing in case was accepted: %v", err)
	}
	var n int
	st.DB.QueryRow(`SELECT COUNT(*) FROM users WHERE username='ADMIN'`).Scan(&n)
	if n != 1 {
		t.Fatalf("a literal comparison is not case-insensitive: %d", n)
	}
	// text that is not marked is in byte order
	st.DB.Exec(`INSERT INTO settings(key,value) VALUES('a','1'),('B','2')`)
	var first string
	st.DB.QueryRow(`SELECT key FROM settings ORDER BY key LIMIT 1`).Scan(&first)
	if first != "B" {
		t.Fatalf("byte order expected, first key %q", first)
	}
}

func TestPostgresMigrationIsRecordedAsTheBaseline(t *testing.T) {
	st := openPG(t)
	sq, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer sq.Close()
	var first, last, n, want int
	if err := sq.DB.QueryRow(`SELECT MAX(version) FROM schema_version`).Scan(&want); err != nil {
		t.Fatal(err)
	}
	// the baseline is one row, every migration after it one more
	if err := st.DB.QueryRow(`SELECT MIN(version), MAX(version), COUNT(*) FROM schema_version`).Scan(&first, &last, &n); err != nil || first != 12 || last != want || n != want-11 {
		t.Fatalf("versions %d to %d, rows %d, %v; SQLite has %d", first, last, n, err, want)
	}
	if !st.Postgres() {
		t.Fatal("not PostgreSQL")
	}
}

func TestBoolArgumentsAndPlaceholdersWork(t *testing.T) {
	st := openPG(t)
	if _, err := st.DB.Exec(`INSERT INTO users(id,username,disabled,created_at) VALUES(?,?,?,?)`, "u_1", "bob", true, "t"); err != nil {
		t.Fatal(err)
	}
	var d int
	if err := st.DB.QueryRow(`SELECT disabled FROM users WHERE id=?1 AND username=?2 AND ?1=?1`, "u_1", "bob").Scan(&d); err != nil || d != 1 {
		t.Fatalf("%d %v", d, err)
	}
	id, err := store.InsertID(st.DB, `INSERT INTO bindings(role_id,subject,scope_kind,created_at) VALUES(?,?,?,?)`, "r", "user:u_1", "all", "t")
	if err != nil || id < 1 {
		t.Fatalf("InsertID %d %v", id, err)
	}
	var one int
	if err := st.DB.QueryRow(`SELECT 1 FROM bindings WHERE EXISTS (SELECT 1 FROM `+st.JSONEach(`?`)+` WHERE value=?)`, `["a","b"]`, "b").Scan(&one); err != nil {
		t.Fatalf("json list: %v", err)
	}
	if err := st.DB.QueryRow(`SELECT 1 FROM bindings WHERE EXISTS (SELECT 1 FROM `+st.JSONEach(`?`)+` WHERE value=?)`, `["a","b"]`, "c").Scan(&one); err != sql.ErrNoRows {
		t.Fatalf("json list found a value that is not there: %v", err)
	}
	if err := st.DB.QueryRow(`SELECT 1 WHERE 'x' IN (SELECT value FROM `+st.JSONEach(`?`)+`)`, `not json at all`).Scan(&one); err == nil {
		t.Log("a malformed list is an error on SQLite and PostgreSQL alike; here it was not")
	}
}

// Transactions take the writer lock: the second waits for the first, and gives up after the lock wait.
func TestTransactionsAreSerialized(t *testing.T) {
	st := openPG(t)
	tx1, err := st.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	got := make(chan error, 1)
	go func() {
		tx2, err := st.DB.Begin()
		if err == nil {
			tx2.Rollback()
		}
		got <- err
	}()
	select {
	case err := <-got:
		t.Fatalf("a second transaction began while the first was open: %v", err)
	case <-time.After(700 * time.Millisecond):
	}
	tx1.Commit()
	if err := <-got; err != nil {
		t.Fatalf("the second transaction did not get the lock after the first ended: %v", err)
	}

	// a lock that is never released ends the wait with an error that counts as unavailable
	tx1, _ = st.DB.Begin()
	defer tx1.Rollback()
	start := time.Now()
	tx3, err := st.DB.Begin()
	if err == nil {
		tx3.Rollback()
		t.Fatal("got the lock twice")
	}
	if d := time.Since(start); d < 4*time.Second || d > 9*time.Second {
		t.Fatalf("lock wait of %v, want about 5 s", d)
	}
	if !store.Unavailable(err) {
		t.Fatalf("a lock wait that ended is not Unavailable: %v", err)
	}
}

// Only one commander may use a database; a second waits, then is refused with a clear error.
func TestOnlyOneInstanceHoldsTheDatabase(t *testing.T) {
	url := storetest.PostgresURL()
	a := openPG(t)
	if err := a.LockInstance(context.Background(), 2*time.Second, func(error) {}); err != nil {
		t.Fatal(err)
	}
	// the same schema, a second store
	name := ""
	if err := a.DB.QueryRow(`SELECT current_schema()`).Scan(&name); err != nil {
		t.Fatal(err)
	}
	b, err := store.OpenPostgres(context.Background(), store.PostgresOptions{URL: url, Schema: name, MaxConns: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	start := time.Now()
	err = b.LockInstance(context.Background(), 2*time.Second, func(error) {})
	if err == nil || !strings.Contains(err.Error(), "only one commander") {
		t.Fatalf("a second commander got the lock: %v", err)
	}
	if time.Since(start) < 1500*time.Millisecond {
		t.Fatalf("did not wait for the old instance: %v", time.Since(start))
	}
	// when the first one goes the second can start
	a.Close()
	if err := b.LockInstance(context.Background(), 5*time.Second, func(error) {}); err != nil {
		t.Fatalf("the lock was not released with the first instance: %v", err)
	}
}

// A statement that violates a unique key is told from other errors on both databases.
func TestIsUniqueOnBothDatabases(t *testing.T) {
	for name, open := range map[string]func(*testing.T) *store.Store{
		"sqlite":   func(t *testing.T) *store.Store { st, _ := store.Open(t.TempDir()); return st },
		"postgres": openPG,
	} {
		t.Run(name, func(t *testing.T) {
			st := open(t)
			defer st.Close()
			st.DB.Exec(`INSERT INTO roles(id,name,created_at) VALUES('a','Same','t')`)
			_, err := st.DB.Exec(`INSERT INTO roles(id,name,created_at) VALUES('b','SAME','t')`)
			if !store.IsUnique(err) {
				t.Fatalf("not recognised: %v", err)
			}
			_, err = st.DB.Exec(`INSERT INTO roles(id,name,created_at) VALUES('b','Other')`)
			if err == nil || store.IsUnique(err) {
				t.Fatalf("a NOT NULL violation is not a unique violation: %v", err)
			}
		})
	}
}

// Concurrent statements on one database all work: the pool, the lock and the rewriting hold up.
func TestConcurrentTransactions(t *testing.T) {
	st := openPG(t)
	var wg sync.WaitGroup
	errs := make(chan error, 20)
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			tx, err := st.DB.Begin()
			if err != nil {
				errs <- err
				return
			}
			defer tx.Rollback()
			var n int
			tx.QueryRow(`SELECT COUNT(*) FROM settings`).Scan(&n)
			if _, err := tx.Exec(`INSERT INTO settings(key,value) VALUES(?,?)`, fmt.Sprint("k", i), fmt.Sprint(n)); err != nil {
				errs <- err
				return
			}
			errs <- tx.Commit()
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	// serialized: every transaction saw the rows of the ones before it
	rows, _ := st.DB.Query(`SELECT value FROM settings`)
	seen := map[string]bool{}
	for rows.Next() {
		var v string
		rows.Scan(&v)
		seen[v] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	rows.Close()
	if len(seen) != 20 {
		t.Fatalf("%d distinct counts, want 20: the transactions overlapped", len(seen))
	}
}
