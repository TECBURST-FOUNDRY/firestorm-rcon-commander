// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

// Review 1 of the PostgreSQL PR, S1, S2, M1: the lock connection.

// fastLock makes the lock timings short for a test.
func fastLock(t *testing.T) {
	t.Helper()
	p, r, pt := lockPing, lockRetry, lockPingTimeout
	lockPing, lockRetry, lockPingTimeout = 100*time.Millisecond, 3*time.Second, time.Second
	t.Cleanup(func() { lockPing, lockRetry, lockPingTimeout = p, r, pt })
}

func pgURL(t *testing.T) string {
	t.Helper()
	u := os.Getenv("PANEL_TEST_DATABASE_URL")
	if u == "" {
		t.Skip("PostgreSQL only: set PANEL_TEST_DATABASE_URL")
	}
	return u
}

var lockSchemaSeq atomic.Int64

// openLocked opens (or, with the same schema, joins) a schema with the instance lock.
func openLocked(t *testing.T, schema string, wait time.Duration, lost func(error)) (*Store, error) {
	t.Helper()
	st, err := OpenPostgres(context.Background(), PostgresOptions{URL: pgURL(t), Schema: schema, MaxConns: 3, IdleTime: time.Second, LockWait: wait, OnLockLost: lost})
	if err == nil {
		t.Cleanup(func() { st.Close() })
	}
	return st, err
}

func newSchema(t *testing.T) string {
	t.Helper()
	name := fmt.Sprintf("lk%d_%d", os.Getpid(), lockSchemaSeq.Add(1))
	t.Cleanup(func() { DropSchemas(context.Background(), pgURL(t), []string{name}) })
	return name
}

// sideConn is a second connection to the database, for what happens to the first from outside. It looks at the
// schema of the store (the lock key holds database and schema).
func sideConn(t *testing.T, schema string) *pgx.Conn {
	t.Helper()
	c, err := pgx.Connect(context.Background(), pgURL(t))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Exec(context.Background(), `SET search_path TO `+pgx.Identifier{schema}.Sanitize()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close(context.Background()) })
	return c
}

// S1: the old session of this process may still hold the lock on the server (a half-open connection). Its PID is
// remembered, the lock is taken by ending that session, and a lock held by anybody else stops the program at once.
func TestOldOwnSessionIsEndedAndSomebodyElsesLockStopsAtOnce(t *testing.T) {
	fastLock(t)
	schema := newSchema(t)
	lost := make(chan error, 1)
	a, err := openLocked(t, schema, time.Second, func(err error) { lost <- err })
	if err != nil {
		t.Fatal(err)
	}
	old := a.pg.session
	if old.pid == 0 || old.start.IsZero() {
		t.Fatalf("the lock session is not remembered with its PID and start time: %+v", old)
	}
	// somebody else (another PID) asks: it is another commander, no waiting
	b, err := openLocked(t, schema, time.Millisecond, nil)
	if !errors.Is(err, errInstanceHeld) {
		t.Fatalf("a second commander got the lock: %v %v", b, err)
	}
	// the holder looked at from a second session is "other" for a different PID and "ours" for the remembered one
	ctx := context.Background()
	c := sideConn(t, schema)
	if v := a.pg.holder(ctx, c, lockSession{pid: old.pid + 1, start: old.start}); v != holderOther {
		t.Fatalf("a lock held by another PID: verdict %v", v)
	}
	if v := a.pg.holder(ctx, c, lockSession{pid: old.pid, start: old.start.Add(time.Second)}); v != holderOther {
		t.Fatalf("a lock held by a session with our PID that started at another time: verdict %v", v)
	}
	if v := a.pg.holder(ctx, c, old); v != holderGone {
		t.Fatalf("a lock held by our own old PID: verdict %v", v)
	}
	var n int
	for i := 0; i < 50; i++ { // the session is gone
		c.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE pid=$1`, old.pid).Scan(&n)
		if n == 0 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if n != 0 {
		t.Fatal("the old session was not ended")
	}
}

// S2: while the lock is lost, writes are refused with 503-class errors; reads still work.
func TestWritesAreRefusedWhileTheLockIsLost(t *testing.T) {
	a, err := openLocked(t, newSchema(t), time.Second, nil)
	if err != nil {
		t.Fatal(err)
	}
	a.pg.lost.Store(true)
	defer a.pg.lost.Store(false)
	for name, f := range map[string]func() error{
		"insert": func() error { _, err := a.DB.Exec(`INSERT INTO settings(key,value) VALUES('a','b')`); return err },
		"returning": func() error {
			var id int64
			return a.DB.QueryRow(`INSERT INTO bans(name,created_at) VALUES('x','t') RETURNING id`).Scan(&id)
		},
		"begin": func() error {
			tx, err := a.DB.Begin()
			if err == nil {
				tx.Rollback()
			}
			return err
		},
	} {
		if err := f(); !errors.Is(err, ErrLockLost) || !Unavailable(err) {
			t.Errorf("%s: %v", name, err)
		}
	}
	var n int
	if err := a.DB.QueryRow(`SELECT COUNT(*) FROM settings`).Scan(&n); err != nil {
		t.Fatalf("a read while the lock is lost: %v", err)
	}
}

// S1/S2: the lock connection is killed from outside: the lock is taken again, writes work again, the program is not
// stopped.
func TestKilledLockConnectionIsTakenAgain(t *testing.T) {
	fastLock(t)
	lost := make(chan error, 1)
	a, err := openLocked(t, newSchema(t), time.Second, func(err error) { lost <- err })
	if err != nil {
		t.Fatal(err)
	}
	old := a.pg.session.pid
	c := sideConn(t, "public")
	if _, err := c.Exec(context.Background(), `SELECT pg_terminate_backend($1)`, int32(old)); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		a.pg.mu.Lock()
		pid := a.pg.session.pid
		a.pg.mu.Unlock()
		if pid != old && !a.pg.lost.Load() {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	select {
	case err := <-lost:
		t.Fatalf("the program was stopped: %v", err)
	default:
	}
	if a.pg.lost.Load() {
		t.Fatal("the lock was not taken again")
	}
	if _, err := a.DB.Exec(`INSERT INTO settings(key,value) VALUES('k','v')`); err != nil {
		t.Fatalf("writes after the lock is back: %v", err)
	}
}

// S1: when the lock connection dies and somebody else takes the lock, the program is told to stop.
func TestLockTakenBySomebodyElseStopsTheProgram(t *testing.T) {
	fastLock(t)
	schema := newSchema(t)
	lost := make(chan error, 1)
	a, err := openLocked(t, schema, time.Second, func(err error) { lost <- err })
	if err != nil {
		t.Fatal(err)
	}
	// take the lock away as a second commander would, once the first one's session is gone
	c := sideConn(t, schema)
	ctx := context.Background()
	if _, err := c.Exec(ctx, `SELECT pg_terminate_backend($1)`, a.pg.session.pid); err != nil {
		t.Fatal(err)
	}
	var got bool
	for i := 0; i < 100 && !got; i++ {
		// the other commander: same key as the store's lock
		c.QueryRow(ctx, `SELECT pg_try_advisory_lock(`+lockKeyExpr("instance")+`)`).Scan(&got)
		time.Sleep(10 * time.Millisecond)
	}
	if !got {
		t.Fatal("the test could not take the lock")
	}
	select {
	case err := <-lost:
		if !errors.Is(err, errInstanceHeld) {
			t.Fatalf("%v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the program was not told to stop")
	}
}

// A second instance waits for the first to go.
func TestSecondInstanceWaitsForTheFirst(t *testing.T) {
	schema := newSchema(t)
	a, err := openLocked(t, schema, time.Second, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := openLocked(t, schema, time.Second, nil); !errors.Is(err, errInstanceHeld) {
		t.Fatalf("the second instance did not wait and then refuse: %v", err)
	}
	got := make(chan error, 1)
	go func() {
		b, err := OpenPostgres(context.Background(), PostgresOptions{URL: pgURL(t), Schema: schema, MaxConns: 2, LockWait: 10 * time.Second})
		if err == nil {
			defer b.Close()
		}
		got <- err
	}()
	time.Sleep(1500 * time.Millisecond)
	select {
	case err := <-got:
		t.Fatalf("the second instance did not wait: %v", err)
	default:
	}
	a.Close()
	select {
	case err := <-got:
		if err != nil {
			t.Fatalf("the second instance did not get in after the first went: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the second instance never got in")
	}
}

// M1: closing while the watcher ticks does not panic.
func TestCloseWhileTheWatcherTicksDoesNotPanic(t *testing.T) {
	p, pt := lockPing, lockPingTimeout
	lockPing, lockPingTimeout = time.Millisecond, 100*time.Millisecond
	defer func() { lockPing, lockPingTimeout = p, pt }()
	schema := newSchema(t)
	for i := 0; i < 15; i++ {
		st, err := OpenPostgres(context.Background(), PostgresOptions{URL: pgURL(t), Schema: schema, MaxConns: 2, LockWait: time.Second})
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Duration(i) * time.Millisecond)
		st.Close()
	}
}

// S2 without a server: the refusal is in the driver connection, before anything is sent.
func TestPgConnRefusesWritesWhenLockIsLost(t *testing.T) {
	old := stmtTimeout
	stmtTimeout = 200 * time.Millisecond
	defer func() { stmtTimeout = old }()
	h, p := silentServer(t, true)
	cfg, err := parsePGConfig("postgres://u:pw@" + h + ":" + p + "/d?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	var lost atomic.Bool
	db := sql.OpenDB(&pgConnector{inner: stdlib.GetConnector(*cfg), desc: connDesc{Host: h, Port: p, Database: "d", User: "u"}, lost: &lost})
	defer db.Close()
	lost.Store(true)
	if _, err := db.Exec(`UPDATE t SET a=1`); !errors.Is(err, ErrLockLost) {
		t.Fatalf("exec: %v", err)
	}
	var id int
	if err := db.QueryRow(`INSERT INTO t(a) VALUES(1) RETURNING id`).Scan(&id); !errors.Is(err, ErrLockLost) {
		t.Fatalf("insert returning: %v", err)
	}
	if _, err := db.Begin(); !errors.Is(err, ErrLockLost) {
		t.Fatalf("begin: %v", err)
	}
	if err := db.QueryRow(`SELECT 1`).Scan(&id); errors.Is(err, ErrLockLost) {
		t.Fatalf("a read was refused: %v", err)
	}
	if !isWrite("  \n insert into x") || isWrite("SELECT 1") || isWrite("WITH a AS (SELECT 1) SELECT 1") {
		t.Fatal("isWrite")
	}
}

// An outage is not a lost lock: when the database stops answering, writes are refused but the program is not told to
// stop (it goes on enforcing bans from memory); only somebody else holding the lock stops it.
func TestOutageOfTheLockConnectionDoesNotStopTheProgram(t *testing.T) {
	oldS := stmtTimeout
	stmtTimeout = 200 * time.Millisecond
	defer func() { stmtTimeout = oldS }()
	p0, r0, pt0 := lockPing, lockRetry, lockPingTimeout
	lockPing, lockRetry, lockPingTimeout = 50*time.Millisecond, 600*time.Millisecond, 200*time.Millisecond
	defer func() { lockPing, lockRetry, lockPingTimeout = p0, r0, pt0 }()
	h, port := silentServer(t, true)
	cfg, err := parsePGConfig("postgres://u:pw@" + h + ":" + port + "/d?sslmode=disable&connect_timeout=1")
	if err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.ConnectConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	p := &pgState{cfg: cfg, desc: connDesc{Host: h, Port: port, Database: "d", User: "u"}, instance: conn, session: lockSession{pid: 1}}
	lostCalled := make(chan error, 1)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); p.watchInstance(ctx, func(err error) { lostCalled <- err }) }()
	time.Sleep(3 * time.Second) // several lockRetry periods of an unreachable database
	select {
	case err := <-lostCalled:
		t.Fatalf("an outage stopped the program: %v", err)
	default:
	}
	if !p.lost.Load() {
		t.Fatal("writes are not refused during the outage")
	}
	cancel()
	<-done
}

// Review 2, F6 (on a real server): every start that takes the lock writes a holder value of its own.
func TestEveryStartWritesItsOwnHolderValue(t *testing.T) {
	schema := newSchema(t)
	read := func(st *Store) string {
		v, found, err := st.SettingErr(holderSetting)
		if err != nil || !found || v == "" {
			t.Fatalf("holder value %q found %v: %v", v, found, err)
		}
		return v
	}
	a, err := openLocked(t, schema, time.Second, nil)
	if err != nil {
		t.Fatal(err)
	}
	first := read(a)
	a.Close()
	b, err := openLocked(t, schema, time.Second, nil)
	if err != nil {
		t.Fatal(err)
	}
	if second := read(b); second == first {
		t.Fatal("a second start did not change the holder value")
	}
}

// Review 2, F6 (on a real server): the lock connection is killed, another commander runs meanwhile (it wrote its own
// value), the first one gets the lock again and must stop.
func TestCommanderThatWasCutOffWhileAnotherRanStops(t *testing.T) {
	fastLock(t)
	schema := newSchema(t)
	lost := make(chan error, 1)
	a, err := openLocked(t, schema, time.Second, func(err error) { lost <- err })
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	c := sideConn(t, schema)
	// what another commander that ran meanwhile leaves behind: its own holder value
	if _, err := c.Exec(ctx, `UPDATE settings SET value='another-commander' WHERE key=$1`, holderSetting); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Exec(ctx, `SELECT pg_terminate_backend($1)`, a.pg.session.pid); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-lost:
		if !errors.Is(err, errStateChanged) {
			t.Fatalf("%v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("the program was not stopped although another commander used the database")
	}
}
