// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package audit

import (
	"strings"
	"testing"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

// Review 1 of the PostgreSQL PR, B2: text PostgreSQL refuses (NUL, invalid UTF-8) is cleaned before it is stored, on
// both databases.
func TestAuditStoresCleanedText(t *testing.T) {
	st, err := storetest.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	l := New(st)
	l.Add(Entry{Actor: "a\x00b", Action: "x", Target: "/api/roles/\xff\x00", Detail: "d"})
	if n := l.Flush(); n != 0 {
		t.Fatalf("%d entries wait", n)
	}
	es, err := l.List(Filter{})
	if err != nil || len(es) != 1 {
		t.Fatalf("%v %v", es, err)
	}
	if es[0].Actor != "ab" || es[0].Target != "/api/roles/�" {
		t.Fatalf("stored %+v", es[0])
	}
}

// B2: a row the database refuses for good (not an outage) is logged and dropped; the rows after it are written.
func TestAuditDropsARowTheDatabaseRefusesAndGoesOn(t *testing.T) {
	storetest.SkipOnPostgres(t, "the refusing row is made with a SQLite trigger")
	st, err := storetest.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if _, err := st.DB.Exec(`CREATE TRIGGER refuse BEFORE INSERT ON audit WHEN NEW.action = 'bad' BEGIN SELECT RAISE(ABORT, 'refused'); END`); err != nil {
		t.Fatal(err)
	}
	l := New(st)
	l.Add(Entry{Action: "bad"})
	l.Add(Entry{Action: "good"})
	if n := l.Flush(); n != 0 {
		t.Fatalf("%d entries still wait behind the refused one", n)
	}
	es, _ := l.List(Filter{})
	if len(es) != 1 || es[0].Action != "good" {
		t.Fatalf("%+v", es)
	}
}

// An outage keeps the row (it is written later).
func TestAuditKeepsARowWhileTheDatabaseIsDown(t *testing.T) {
	st, err := storetest.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	l := New(st)
	storetest.FailTable(t, st, "audit")
	l.Add(Entry{Action: "kept"})
	if l.Flush() != 1 {
		t.Fatal("the row was dropped during an outage")
	}
	storetest.Heal(st)
	if l.Flush() != 0 {
		t.Fatal("the row was not written after the outage")
	}
}

// Review 2, F5: a row is dropped only when the database refuses the data. A full disk (or any other failure that
// is not the data's fault) keeps the row, and it is written when the disk has room again.
func TestAuditKeepsTheRowWhenTheDiskIsFull(t *testing.T) {
	storetest.SkipOnPostgres(t, "the full disk is made with a SQLite pragma")
	st, err := storetest.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	st.DB.SetMaxOpenConns(1)                                         // the pragma belongs to one connection
	if _, err := st.DB.Exec(`PRAGMA max_page_count=1`); err != nil { // SQLite clamps it to the current size
		t.Fatal(err)
	}
	l := New(st)
	l.Add(Entry{Action: "kept", Detail: strings.Repeat("x", 100000)})
	if n := l.Flush(); n != 1 {
		t.Fatalf("%d entries wait on a full disk, want the 1", n)
	}
	if _, err := st.DB.Exec(`PRAGMA max_page_count=100000`); err != nil {
		t.Fatal(err)
	}
	if n := l.Flush(); n != 0 {
		t.Fatalf("%d entries wait after space is back", n)
	}
	es, _ := l.List(Filter{})
	if len(es) != 1 || es[0].Action != "kept" {
		t.Errorf("the audit row was lost by a full disk: %+v", es)
	}
}

// Review 2, F17: a filter the database cannot hold finds nothing, without asking the database.
func TestAuditFilterTheDatabaseCannotHoldFindsNothing(t *testing.T) {
	st, err := storetest.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	l := New(st)
	l.Add(Entry{Actor: "admin", Action: "x"})
	l.Flush()
	storetest.FailTable(t, st, "audit")
	for _, q := range []Query{{Actor: "adm\x00in"}, {ServerID: "s\xff"}, {Action: "x\x00"}} {
		es, total, err := l.Search(q)
		if err != nil || total != 0 || len(es) != 0 {
			t.Errorf("%+v: %v %d %v", q, es, total, err)
		}
	}
}

// Review 2, F10 (B2): AddTx (the config apply writes its audit rows inside its transaction) cleans the text too.
func TestAddTxStoresCleanedText(t *testing.T) {
	st, err := storetest.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	l := New(st)
	tx, err := st.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := l.AddTx(tx, Entry{Actor: "a\x00b", Action: "x", Target: "/\xff", Detail: "d\x00"}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	es, err := l.List(Filter{})
	if err != nil || len(es) != 1 || es[0].Actor != "ab" || es[0].Target != "/�" || es[0].Detail != "d" {
		t.Fatalf("%+v %v", es, err)
	}
}
