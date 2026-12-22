// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/stdlib"
)

// The wrapper must keep every optional database/sql/driver interface pgx's connection has (context, prepare,
// transaction options, ping, session reset, named values): a missing one changes how database/sql uses the
// connection without any error.
func TestPgConnKeepsDriverInterfaces(t *testing.T) {
	optional := []reflect.Type{
		reflect.TypeFor[driver.Pinger](), reflect.TypeFor[driver.SessionResetter](), reflect.TypeFor[driver.Validator](),
		reflect.TypeFor[driver.ExecerContext](), reflect.TypeFor[driver.QueryerContext](), reflect.TypeFor[driver.ConnPrepareContext](),
		reflect.TypeFor[driver.ConnBeginTx](), reflect.TypeFor[driver.NamedValueChecker](),
		reflect.TypeFor[driver.Execer](), reflect.TypeFor[driver.Queryer](), //nolint:staticcheck // deprecated, still checked
	}
	inner, wrapped := reflect.TypeFor[*stdlib.Conn](), reflect.TypeFor[*pgConn]()
	seen := 0
	for _, it := range optional {
		if inner.Implements(it) {
			seen++
			if !wrapped.Implements(it) {
				t.Errorf("*pgConn does not implement %v, which *stdlib.Conn does", it)
			}
		}
	}
	if seen < 6 {
		t.Fatalf("only %d optional interfaces found on *stdlib.Conn: the list in this test is stale", seen)
	}
}

func TestPgConnBoolArgumentsAreIntegers(t *testing.T) {
	c := &pgConn{Conn: &stdlib.Conn{}}
	tr, fa := true, false
	for _, tc := range []struct{ in, want any }{{true, int64(1)}, {false, int64(0)}, {&tr, int64(1)}, {&fa, int64(0)}, {"text", "text"}, {int64(7), int64(7)}, {nil, nil}} {
		nv := &driver.NamedValue{Value: tc.in}
		if err := c.CheckNamedValue(nv); err != nil {
			t.Fatal(err)
		}
		if nv.Value != tc.want {
			t.Errorf("CheckNamedValue(%#v) = %#v, want %#v", tc.in, nv.Value, tc.want)
		}
	}
}

// A refused connection names host, port, database and user, never the password or anything pgx wrote.
func TestConnectErrorHoldsNoSecret(t *testing.T) {
	const pw = "s3cr3t-pa$$word-9f2"
	for _, url := range []string{
		"postgres://app:" + pw + "@127.0.0.1:1/appdb?sslmode=disable",
		"postgres://app:" + pw + "@127.0.0.1:1/appdb?sslmode=disable&connect_timeout=1",
		"postgres://app:" + pw + "@no-such-host.invalid:5432/appdb?sslmode=disable",
	} {
		_, err := OpenPostgres(context.Background(), PostgresOptions{URL: url, Wait: 0})
		if err == nil {
			t.Fatal("connected to nothing")
		}
		if strings.Contains(err.Error(), pw) || strings.Contains(err.Error(), "s3cr3t") {
			t.Fatalf("the error holds the password: %v", err)
		}
		var ce *ConnectError
		if !errors.As(err, &ce) || !strings.Contains(err.Error(), `database "appdb"`) || !strings.Contains(err.Error(), `user "app"`) {
			t.Fatalf("error does not name database and user: %v", err)
		}
		if !errors.Is(err, ErrUnavailable) || !Unavailable(err) {
			t.Fatalf("a refused connection is not ErrUnavailable: %v", err)
		}
	}
}

// A URL pgx cannot read is reported without any part of it.
func TestBadURLHoldsNoSecret(t *testing.T) {
	for _, url := range []string{"postgres://app:s3cr3t@host:notaport/db", "://s3cr3t", "postgres://app:s3cr3t@/db?sslmode=bogus", "host=h password=s3cr3t port=x"} {
		_, err := OpenPostgres(context.Background(), PostgresOptions{URL: url})
		if err == nil || strings.Contains(err.Error(), "s3cr3t") {
			t.Fatalf("%q: %v", url, err)
		}
	}
}

func TestRetryWaitsForATransientFailureOnly(t *testing.T) {
	d := connDesc{Host: "h", Port: "1", Database: "d", User: "u"}
	n := 0
	err := retryConnect(context.Background(), 5*time.Second, d, func() error {
		if n++; n < 2 {
			return &ConnectError{Desc: d.String(), Reason: "connection refused", Transient: true}
		}
		return nil
	})
	if err != nil || n != 2 {
		t.Fatalf("did not retry: %v after %d tries", err, n)
	}
	n = 0
	err = retryConnect(context.Background(), 5*time.Second, d, func() error {
		n++
		return &ConnectError{Desc: d.String(), Reason: "the server refused the user or password", Transient: false}
	})
	if err == nil || n != 1 {
		t.Fatalf("retried a permanent failure: %v after %d tries", err, n)
	}
	start := time.Now()
	err = retryConnect(context.Background(), 1500*time.Millisecond, d, func() error {
		return &ConnectError{Desc: d.String(), Reason: "connection refused", Transient: true}
	})
	if err == nil || time.Since(start) < time.Second {
		t.Fatalf("gave up too early or never: %v after %v", err, time.Since(start))
	}
}

func TestEveryLaterMigrationHasBothTexts(t *testing.T) {
	for i, m := range laterMigrations {
		if strings.TrimSpace(m.sqlite) == "" || strings.TrimSpace(m.postgres) == "" {
			t.Errorf("migration %d lacks the SQLite or the PostgreSQL text", len(migrations)+i+1)
		}
	}
	if len(migrations) != pgBaselineVersion {
		t.Fatalf("the PostgreSQL baseline is version %d but SQLite has %d first migrations: record the new baseline version", pgBaselineVersion, len(migrations))
	}
}

// Review 1 of the PostgreSQL PR, B4: no call waits for ever on a database that does not answer.

func TestRowsAndStatementKeepDriverInterfaces(t *testing.T) {
	for _, c := range []struct {
		inner, wrapped reflect.Type
		ifaces         []reflect.Type
	}{
		{reflect.TypeFor[*stdlib.Rows](), reflect.TypeFor[*pgRows](), []reflect.Type{
			reflect.TypeFor[driver.RowsColumnTypeDatabaseTypeName](), reflect.TypeFor[driver.RowsColumnTypeLength](),
			reflect.TypeFor[driver.RowsColumnTypePrecisionScale](), reflect.TypeFor[driver.RowsColumnTypeScanType](),
			reflect.TypeFor[driver.RowsColumnTypeNullable]()}},
		{reflect.TypeFor[*stdlib.Stmt](), reflect.TypeFor[*pgStmt](), []reflect.Type{
			reflect.TypeFor[driver.StmtExecContext](), reflect.TypeFor[driver.StmtQueryContext](), reflect.TypeFor[driver.NamedValueChecker]()}},
	} {
		for _, it := range c.ifaces {
			if c.inner.Implements(it) && !c.wrapped.Implements(it) {
				t.Errorf("%v does not implement %v, which %v does", c.wrapped, it, c.inner)
			}
		}
	}
}

func TestConnectTimeoutDefaultAndURLValue(t *testing.T) {
	cfg, err := parsePGConfig("postgres://u:p@127.0.0.1:5432/d?sslmode=disable")
	if err != nil || cfg.ConnectTimeout != connectTimeout || cfg.DialFunc == nil {
		t.Fatalf("%v %v", cfg, err)
	}
	cfg, err = parsePGConfig("postgres://u:p@127.0.0.1:5432/d?sslmode=disable&connect_timeout=2")
	if err != nil || cfg.ConnectTimeout != 2*time.Second {
		t.Fatalf("the URL's connect_timeout was not kept: %v %v", cfg.ConnectTimeout, err)
	}
}

// silentServer accepts connections and never answers (what a database behind a dropping firewall looks like to a
// client that got through the handshake). With startup true it answers the start-up message like PostgreSQL does
// and is silent afterwards.
func silentServer(t *testing.T, startup bool) (host, port string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			t.Cleanup(func() { c.Close() })
			if startup {
				go func() {
					var n [4]byte
					if _, err := io.ReadFull(c, n[:]); err != nil {
						return
					}
					io.CopyN(io.Discard, c, int64(binary.BigEndian.Uint32(n[:]))-4)
					c.Write([]byte{'R', 0, 0, 0, 8, 0, 0, 0, 0}) // AuthenticationOk
					c.Write([]byte{'Z', 0, 0, 0, 5, 'I'})        // ReadyForQuery
					io.Copy(io.Discard, c)                       // every query is read and never answered
				}()
			}
		}
	}()
	h, p, _ := net.SplitHostPort(ln.Addr().String())
	return h, p
}

func TestServerThatNeverAnswersTheStartEndsInAnError(t *testing.T) {
	h, p := silentServer(t, false)
	start := time.Now()
	_, err := OpenPostgres(context.Background(), PostgresOptions{URL: "postgres://u:pw@" + h + ":" + p + "/d?sslmode=disable&connect_timeout=1"})
	if err == nil || !errors.Is(err, ErrUnavailable) || !IsTransient(err) {
		t.Fatalf("%v", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("took %v", d)
	}
}

func TestStatementOnAServerThatNeverAnswersEndsAtTheDeadline(t *testing.T) {
	old := stmtTimeout
	stmtTimeout = 300 * time.Millisecond
	defer func() { stmtTimeout = old }()
	h, p := silentServer(t, true)
	cfg, err := parsePGConfig("postgres://u:pw@" + h + ":" + p + "/d?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	db := sql.OpenDB(&pgConnector{inner: stdlib.GetConnector(*cfg), desc: connDesc{Host: h, Port: p, Database: "d", User: "u"}})
	defer db.Close()
	for name, f := range map[string]func() error{
		"exec":  func() error { _, err := db.Exec(`SELECT 1`); return err },
		"query": func() error { var n int; return db.QueryRow(`SELECT 1`).Scan(&n) },
		"ping":  func() error { return db.Ping() },
	} {
		start := time.Now()
		err := f()
		if err == nil {
			t.Fatalf("%s: got an answer from a silent server", name)
		}
		if d := time.Since(start); d > 3*time.Second {
			t.Fatalf("%s: waited %v", name, d)
		}
		if !Unavailable(err) {
			t.Errorf("%s: %v is not reported as an unavailable database", name, err)
		}
	}
}

// The pool pings an idle connection when it hands it out again (ResetSession), with the caller's context: that
// ping needs the deadline too.
func TestResetSessionOnAServerThatNeverAnswersEndsAtTheDeadline(t *testing.T) {
	old := stmtTimeout
	stmtTimeout = 300 * time.Millisecond
	defer func() { stmtTimeout = old }()
	h, p := silentServer(t, true)
	cfg, err := parsePGConfig("postgres://u:pw@" + h + ":" + p + "/d?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	c := &pgConnector{inner: stdlib.GetConnector(*cfg), desc: connDesc{Host: h, Port: p, Database: "d", User: "u"}}
	conn, err := c.Connect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	done := make(chan error, 1)
	go func() { done <- conn.(*pgConn).ResetSession(context.Background()) }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("answered by a silent server")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("ResetSession waits for ever")
	}
}

// Review 2, F8: a statement that ends at its deadline is the database not answering (ErrUnavailable), not only a
// context error: the API answers 504 "game server timed out" for a bare deadline, and this is not that.
func TestDeadlineOfAStatementIsReportedAsUnavailable(t *testing.T) {
	old, oldTx := stmtTimeout, txTimeout
	stmtTimeout, txTimeout = 200*time.Millisecond, 300*time.Millisecond
	defer func() { stmtTimeout, txTimeout = old, oldTx }()
	h, p := silentServer(t, true)
	cfg, err := parsePGConfig("postgres://u:pw@" + h + ":" + p + "/d?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	db := sql.OpenDB(&pgConnector{inner: stdlib.GetConnector(*cfg), desc: connDesc{Host: h, Port: p, Database: "d", User: "u"}})
	defer db.Close()
	for name, f := range map[string]func() error{
		"exec":  func() error { _, err := db.Exec(`UPDATE t SET a=1`); return err },
		"query": func() error { var n int; return db.QueryRow(`SELECT 1`).Scan(&n) },
		"begin": func() error { _, err := db.Begin(); return err },
	} {
		if err := f(); !errors.Is(err, ErrUnavailable) {
			t.Errorf("%s: %v is not ErrUnavailable", name, err)
		}
	}
}

// Review 2, F15: a transaction that is open when the lock is found lost is not committed: a second commander may
// hold the lock, and its writes must not meet this one's.
func TestCommitAfterTheLockIsLostIsRefused(t *testing.T) {
	f := newFakePG(t, nil)
	var lost atomic.Bool
	db := sql.OpenDB(&pgConnector{inner: stdlib.GetConnector(*f.config(t)), txLock: `SELECT 1`, lost: &lost})
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`INSERT INTO settings(key,value) VALUES('a','b')`); err != nil {
		t.Fatal(err)
	}
	lost.Store(true)
	if err := tx.Commit(); !errors.Is(err, ErrLockLost) {
		t.Fatalf("commit after the lock was lost: %v", err)
	}
	if f.saw("commit") {
		t.Errorf("COMMIT reached the server: %q", f.seen())
	}
	if !f.saw("rollback") {
		t.Errorf("the transaction was not rolled back: %q", f.seen())
	}
	// and with the lock held, a transaction commits
	lost.Store(false)
	tx, err = db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit with the lock held: %v", err)
	}
}
