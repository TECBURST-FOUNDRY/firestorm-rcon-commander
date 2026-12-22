// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package store

import (
	"context"
	"database/sql"
	"testing"
	"time"
)

// A transaction that reads first and writes later must not fail because something else (the audit log, the history)
// wrote in between: SQLite refuses to turn such a read into a write (SQLITE_BUSY, at once, whatever busy_timeout says).
// The transaction takes the writer lock when it begins, as on PostgreSQL, and the other writer waits.
func TestTransactionThatReadsFirstSurvivesAnotherWriter(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	const put = `INSERT INTO settings(key,value) VALUES(?,?)`
	tx, err := s.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	var n int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM settings`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	other := make(chan error, 1)
	go func() { _, err := s.DB.Exec(put, "other", "1"); other <- err }()
	select { // without the lock the other writer is done here; with it, it waits for this transaction
	case err := <-other:
		other <- err
	case <-time.After(300 * time.Millisecond):
	}
	if _, err := tx.Exec(put, "mine", "1"); err != nil {
		t.Fatalf("the write of a transaction that read first: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-other; err != nil {
		t.Fatalf("the other writer: %v", err)
	}
}

// A transaction that only reads (the copy to PostgreSQL) takes no lock: a commander that runs on the same database
// goes on writing, and the reader keeps the state it began with.
func TestReadOnlyTransactionDoesNotHoldUpAWriter(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	count := func(q interface{ QueryRow(string, ...any) *sql.Row }) (n int) {
		if err := q.QueryRow(`SELECT COUNT(*) FROM settings`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	tx, err := s.DB.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	before := count(tx)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second) // less than busy_timeout
	defer cancel()
	if _, err := s.DB.ExecContext(ctx, `INSERT INTO settings(key,value) VALUES('other','1')`); err != nil {
		t.Fatalf("a writer beside a reader: %v", err)
	}
	if n := count(tx); n != before {
		t.Fatalf("the reader saw %d rows, then %d", before, n)
	}
}
