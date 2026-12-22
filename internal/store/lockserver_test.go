// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

// Review 2 of the PostgreSQL PR, F4: the server ends what the client cannot. These tests look at what is sent to the
// server (the fake one: fakepg_test.go); the effect itself is the server's.

// lockScript answers the statements of taking the instance lock: the lock is free, the session is 999.
func lockScript(q string) fakeReply {
	switch {
	case strings.Contains(q, "pg_try_advisory_lock"):
		return fakeReply{cols: []string{"l"}, oids: []uint32{16}, rows: [][]any{{"t"}}}
	case strings.Contains(q, "pg_backend_pid"):
		return fakeReply{cols: []string{"pid", "start"}, oids: []uint32{23, 1184}, rows: [][]any{{"999", "2026-12-21 10:00:00.123456+00"}}}
	}
	return fakeReply{}
}

// A connection that is cut off (the machine dies, the network drops) stays a session on the server until the
// server's own keepalive ends it, by default after about two hours; in that time the lock is held by a ghost and no
// new commander can start. The lock connection asks the server for short keepalives.
func TestLockConnectionAsksTheServerForShortKeepalives(t *testing.T) {
	f := newFakePG(t, lockScript)
	p := &pgState{cfg: f.config(t), desc: connDesc{Host: f.host, Port: f.port, Database: "d", User: "u"}}
	c, _, err := p.acquireInstance(context.Background(), time.Second, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close(context.Background())
	for _, k := range []string{"tcp_keepalives_idle", "tcp_keepalives_interval", "tcp_keepalives_count"} {
		if !f.saw(k) {
			t.Errorf("the lock connection did not set %s on the server; sent: %q", k, f.seen())
		}
	}
}

// A transaction that is left open (the network dropped while the program held it) keeps the writer lock on the
// server and every other transaction fails with 55P03 until it ends. The server ends it by itself.
func TestTransactionHasAnIdleTimeoutOnTheServer(t *testing.T) {
	f := newFakePG(t, nil)
	c := &pgConnector{inner: stdlib.GetConnector(*f.config(t)), txLock: `SELECT 1`}
	db := sql.OpenDB(c)
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	tx.Rollback()
	if !f.saw("SET LOCAL idle_in_transaction_session_timeout") {
		t.Errorf("the transaction has no idle timeout on the server; sent: %q", f.seen())
	}
	if !f.saw("SET LOCAL lock_timeout") {
		t.Errorf("the lock timeout is gone; sent: %q", f.seen())
	}
}

// Review 2, F7: the session is told apart from the server's own answer (pg_backend_pid() and the start time of the
// backend), never from what the connection announced at start-up: a connection pooler announces a number of its own,
// and then our old session would always look foreign and the program would stop at once.
func TestLockSessionComesFromTheServersAnswer(t *testing.T) {
	f := newFakePG(t, lockScript)
	p := &pgState{cfg: f.config(t), desc: connDesc{Host: f.host, Port: f.port, Database: "d", User: "u"}}
	c, sess, err := p.acquireInstance(context.Background(), time.Second, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close(context.Background())
	want := time.Date(2026, 12, 21, 10, 0, 0, 123456000, time.UTC)
	if sess.pid != 999 || !sess.start.Equal(want) {
		t.Errorf("session %+v, want pid 999 started %v (the start-up announced %d)", sess, want, c.PgConn().PID())
	}
}

// holderScript answers the look at the lock's holder: the session that holds it is (pid, start).
func holderScript(pid, start string) func(string) fakeReply {
	return func(q string) fakeReply {
		switch {
		case strings.Contains(q, "FROM pg_locks"):
			return fakeReply{cols: []string{"pid", "start"}, oids: []uint32{23, 1184}, rows: [][]any{{pid, start}}}
		case strings.Contains(q, "pg_terminate_backend"):
			return fakeReply{cols: []string{"t"}, oids: []uint32{16}, rows: [][]any{{"t"}}}
		}
		return fakeReply{}
	}
}

// Review 2, F7: only a session with our PID and our start time is ours to end. The PID alone could be another
// commander's session after the database server restarted.
func TestOnlyOurOwnSessionIsEnded(t *testing.T) {
	t0 := time.Date(2026, 12, 21, 10, 0, 0, 123456000, time.UTC)
	const held = "2026-12-21 10:00:00.123456+00"
	for _, tc := range []struct {
		name       string
		pid, start string
		old        lockSession
		want       holderVerdict
		ended      bool
	}{
		{"ours", "999", held, lockSession{999, t0}, holderGone, true},
		{"same PID, started at another time", "999", "2026-12-21 11:30:00+00", lockSession{999, t0}, holderOther, false},
		{"another PID", "1000", held, lockSession{999, t0}, holderOther, false},
		{"start time not visible (another user's session)", "999", "", lockSession{999, t0}, holderOther, false},
		{"our start time was never known", "999", held, lockSession{pid: 999}, holderOther, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			script := holderScript(tc.pid, tc.start)
			f := newFakePG(t, func(q string) fakeReply {
				r := script(q)
				if tc.start == "" && strings.Contains(q, "FROM pg_locks") {
					r.rows = [][]any{{tc.pid, nil}}
				}
				return r
			})
			c, err := pgx.ConnectConfig(context.Background(), f.config(t))
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close(context.Background())
			p := &pgState{}
			if got := p.holder(context.Background(), c, tc.old); got != tc.want {
				t.Errorf("verdict %v, want %v", got, tc.want)
			}
			if ended := f.saw("pg_terminate_backend"); ended != tc.ended {
				t.Errorf("session ended: %v, want %v; sent %q", ended, tc.ended, f.seen())
			}
			if tc.ended && !f.saw("pg_terminate_backend", "backend_start") {
				t.Errorf("the session is ended by PID alone, not by PID and start time: %q", f.seen())
			}
		})
	}
}

// runWatcher runs the watcher of a lock connection against a fake server, cuts the connection and returns what the
// watcher did: the error it stopped the program with (nil: it did not), and whether the lock was held again at the
// end.
func runWatcher(t *testing.T, f *fakePG, sess lockSession, holderValue string) (stopped error, held bool) {
	t.Helper()
	p0, r0, pt0 := lockPing, lockRetry, lockPingTimeout
	lockPing, lockRetry, lockPingTimeout = 30*time.Millisecond, time.Second, 200*time.Millisecond
	t.Cleanup(func() { lockPing, lockRetry, lockPingTimeout = p0, r0, pt0 })
	cfg := f.config(t)
	conn, err := pgx.ConnectConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	p := &pgState{cfg: cfg, desc: connDesc{Host: f.host, Port: f.port, Database: "d", User: "u"}, instance: conn, session: sess, holderValue: holderValue}
	stoppedCh := make(chan error, 1)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); p.watchInstance(ctx, func(err error) { stoppedCh <- err }) }()
	f.dropConns()
	select {
	case stopped = <-stoppedCh:
	case <-time.After(1500 * time.Millisecond): // long enough for the lock to be taken again
	}
	held = !p.lost.Load()
	cancel()
	<-done
	return stopped, held
}

// holderWatch is runWatcher for the holder value: valueOnServer is what the settings hold when the lock is taken
// again ("" = no row).
func holderWatch(t *testing.T, mine, valueOnServer string) (stopped error, held bool) {
	t.Helper()
	f := newFakePG(t, func(q string) fakeReply {
		if strings.Contains(q, "FROM settings") {
			if valueOnServer == "" {
				return fakeReply{cols: []string{"value"}}
			}
			return fakeReply{cols: []string{"value"}, rows: [][]any{{valueOnServer}}}
		}
		return lockScript(q)
	})
	return runWatcher(t, f, lockSession{pid: 999, start: time.Date(2026, 12, 21, 10, 0, 0, 123456000, time.UTC)}, mine)
}

// Review 2, F6: after the lock connection was lost and the lock is taken again, the holder value written at the
// start must still be in the settings. If it is not (another commander ran meanwhile and wrote its own, or the
// database was restored from a backup, or emptied), the state in memory is old: bans, roles and providers may have
// changed. The program stops, and the service manager starts it with fresh state.
func TestAnotherHolderValueStopsTheProgram(t *testing.T) {
	for name, onServer := range map[string]string{"another commander wrote its own": "other", "the row is gone": ""} {
		stopped, _ := holderWatch(t, "mine", onServer)
		if !errors.Is(stopped, errStateChanged) {
			t.Errorf("%s: the program was told %v, want errStateChanged", name, stopped)
		}
	}
}

// Review 2, F6: the same value means nobody else used the database; the lock is held again and the program goes on.
func TestSameHolderValueGoesOn(t *testing.T) {
	stopped, held := holderWatch(t, "mine", "mine")
	if stopped != nil || !held {
		t.Errorf("stopped %v, lock held again %v", stopped, held)
	}
}

// Review 2, F11: when the time to take the lock again runs out although nobody else holds it (our own old session
// was just ended and the server needs a moment), that is no "another commander": the watcher tries again. Only a
// holder who is somebody else makes errInstanceHeld, and at the start (nothing known about the holder) it stays
// what it was.
func TestOnlyAForeignHolderIsAnotherCommander(t *testing.T) {
	f := newFakePG(t, func(q string) fakeReply {
		if strings.Contains(q, "pg_try_advisory_lock") {
			return fakeReply{cols: []string{"l"}, oids: []uint32{16}, rows: [][]any{{"f"}}} // always held
		}
		return lockScript(q)
	})
	p := &pgState{cfg: f.config(t), desc: connDesc{Host: f.host, Port: f.port, Database: "d", User: "u"}}
	for _, tc := range []struct {
		name   string
		onHeld func(context.Context, *pgx.Conn) holderVerdict
		other  bool // errInstanceHeld expected
	}{
		{"start: nothing known about the holder", nil, true},
		{"somebody else holds it", func(context.Context, *pgx.Conn) holderVerdict { return holderOther }, true},
		{"our own old session was ended", func(context.Context, *pgx.Conn) holderVerdict { return holderGone }, false},
		{"the holder cannot be told", func(context.Context, *pgx.Conn) holderVerdict { return holderUnknown }, false},
	} {
		_, _, err := p.acquireInstance(context.Background(), 700*time.Millisecond, tc.onHeld)
		if err == nil {
			t.Fatalf("%s: got the lock", tc.name)
		}
		if got := errors.Is(err, errInstanceHeld); got != tc.other {
			t.Errorf("%s: errInstanceHeld = %v (%v), want %v", tc.name, got, err, tc.other)
		}
	}
}

// Review 2, F9: while the watcher knows that the database does not answer, nothing waits for it: reads fail at once
// like writes, so that a queue of callers (a pool of 10, 100 requests) does not wait one deadline after the other.
func TestNothingQueuesUpOnADatabaseThatIsKnownToBeDown(t *testing.T) {
	oldS := stmtTimeout
	stmtTimeout = 500 * time.Millisecond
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
	st := &pgState{cfg: cfg, desc: connDesc{Host: h, Port: port, Database: "d", User: "u"}, instance: conn}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); st.watchInstance(ctx, func(error) {}) }()
	defer func() { cancel(); <-done }()

	db := sql.OpenDB(&pgConnector{inner: stdlib.GetConnector(*cfg), desc: st.desc, lost: &st.lost, down: &st.down})
	db.SetMaxOpenConns(10)
	defer db.Close()
	var wg sync.WaitGroup
	var mu sync.Mutex
	var longest time.Duration
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			start := time.Now()
			var n int
			err := db.QueryRow(`SELECT 1`).Scan(&n)
			mu.Lock()
			if d := time.Since(start); d > longest {
				longest = d
			}
			mu.Unlock()
			if !Unavailable(err) {
				t.Errorf("an answer from a silent server: %v", err)
			}
		}()
	}
	wg.Wait()
	if longest > 2*stmtTimeout {
		t.Errorf("the longest wait was %v with a deadline of %v: the callers queued up one deadline after the other", longest, stmtTimeout)
	}
	if !st.down.Load() {
		t.Error("the watcher did not find out that the database does not answer")
	}
}

// Review 2, F9: the flag fails every statement, reads included, and every new connection, before anything is sent.
func TestKnownDownDatabaseFailsEveryStatementAtOnce(t *testing.T) {
	f := newFakePG(t, nil)
	var down atomic.Bool
	db := sql.OpenDB(&pgConnector{inner: stdlib.GetConnector(*f.config(t)), txLock: `SELECT 1`, down: &down})
	defer db.Close()
	var n int
	if err := db.QueryRow(`SELECT 1`).Scan(&n); err != nil && !strings.Contains(err.Error(), "scan") {
		t.Logf("before: %v", err) // the fake answers no rows: only that a statement reaches the server matters
	}
	before := len(f.seen())
	if before == 0 {
		t.Fatal("the statement did not reach the server while the database is up")
	}
	down.Store(true)
	for name, fn := range map[string]func() error{
		"read":  func() error { var n int; return db.QueryRow(`SELECT 1`).Scan(&n) },
		"write": func() error { _, err := db.Exec(`UPDATE t SET a=1`); return err },
		"begin": func() error { _, err := db.Begin(); return err },
	} {
		start := time.Now()
		err := fn()
		if !errors.Is(err, ErrDown) || !errors.Is(err, ErrUnavailable) {
			t.Errorf("%s: %v", name, err)
		}
		if d := time.Since(start); d > 100*time.Millisecond {
			t.Errorf("%s took %v", name, d)
		}
	}
	if got := len(f.seen()); got != before {
		t.Errorf("%d statements were sent although the database is known to be down", got-before)
	}
	down.Store(false)
	var m int
	db.QueryRow(`SELECT 1`).Scan(&m)
	if len(f.seen()) == before {
		t.Error("statements still do not go out after the flag is cleared")
	}
}

// Review 2, F10 (S1): the watcher ends the old session of this very commander, and only that one, when the lock is
// held after a lost connection. The first time it asks for the lock the old session still holds it.
func TestWatcherEndsItsOwnOldSessionAndTakesTheLock(t *testing.T) {
	var mu sync.Mutex
	tries := 0
	t0 := "2026-12-21 10:00:00.123456+00"
	f := newFakePG(t, func(q string) fakeReply {
		switch {
		case strings.Contains(q, "pg_try_advisory_lock"):
			mu.Lock()
			defer mu.Unlock()
			tries++
			held := "f"
			if tries > 1 { // the old session is gone after it was ended
				held = "t"
			}
			return fakeReply{cols: []string{"l"}, oids: []uint32{16}, rows: [][]any{{held}}}
		case strings.Contains(q, "FROM pg_locks"):
			return fakeReply{cols: []string{"pid", "start"}, oids: []uint32{23, 1184}, rows: [][]any{{"999", t0}}}
		case strings.Contains(q, "pg_terminate_backend"):
			return fakeReply{cols: []string{"t"}, oids: []uint32{16}, rows: [][]any{{"t"}}}
		}
		return lockScript(q)
	})
	lost, held := runWatcher(t, f, lockSession{pid: 999, start: time.Date(2026, 12, 21, 10, 0, 0, 123456000, time.UTC)}, "")
	if lost != nil || !held {
		t.Fatalf("stopped %v, lock held again %v", lost, held)
	}
	if !f.saw("pg_terminate_backend", "backend_start") {
		t.Errorf("the old session of this commander was not ended: %q", f.seen())
	}
}

// And a lock held by a session that is not ours stops the program at once, without ending anything.
func TestWatcherLeavesAForeignSessionAloneAndStops(t *testing.T) {
	f := newFakePG(t, func(q string) fakeReply {
		switch {
		case strings.Contains(q, "pg_try_advisory_lock"):
			return fakeReply{cols: []string{"l"}, oids: []uint32{16}, rows: [][]any{{"f"}}}
		case strings.Contains(q, "FROM pg_locks"):
			return fakeReply{cols: []string{"pid", "start"}, oids: []uint32{23, 1184}, rows: [][]any{{"1234", "2026-12-21 11:00:00+00"}}}
		}
		return lockScript(q)
	})
	lost, _ := runWatcher(t, f, lockSession{pid: 999, start: time.Date(2026, 12, 21, 10, 0, 0, 123456000, time.UTC)}, "")
	if !errors.Is(lost, errInstanceHeld) {
		t.Fatalf("a lock held by another commander: %v", lost)
	}
	if f.saw("pg_terminate_backend") {
		t.Errorf("a session of another commander was ended: %q", f.seen())
	}
}

// Review 3, R2: the lock was taken again, then the connection broke before the holder value was read. The server may
// still have that session, which holds the lock: it is ours, not another commander, and is ended.
func TestSessionThatWasCutOffRightAfterTakingTheLockIsOurs(t *testing.T) {
	o := stmtTimeout
	stmtTimeout = 200 * time.Millisecond
	defer func() { stmtTimeout = o }()
	var mu sync.Mutex
	locks, ended := 0, false
	bit := func(v string) fakeReply {
		return fakeReply{cols: []string{"b"}, oids: []uint32{16}, rows: [][]any{{v}}}
	}
	session := fakeReply{cols: []string{"pid", "start"}, oids: []uint32{23, 1184}, rows: [][]any{{"1000", "2026-12-21 11:00:00+00"}}}
	f := newFakePG(t, func(q string) fakeReply {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case strings.Contains(q, "pg_terminate_backend"):
			ended = true
			return bit("t")
		case strings.Contains(q, "pg_try_advisory_lock"):
			locks++
			if locks == 1 || ended {
				return bit("t")
			}
			return bit("f")
		case strings.Contains(q, "FROM pg_locks"), strings.Contains(q, "pg_backend_pid"):
			return session
		case strings.Contains(q, "FROM settings"):
			if ended {
				return fakeReply{cols: []string{"value"}, rows: [][]any{{"mine"}}}
			}
			return fakeReply{hang: true}
		}
		return fakeReply{}
	})
	stopped, held := runWatcher(t, f, lockSession{pid: 999, start: time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)}, "mine")
	if stopped != nil || !held {
		t.Errorf("stopped %v, lock held again %v", stopped, held)
	}
}
