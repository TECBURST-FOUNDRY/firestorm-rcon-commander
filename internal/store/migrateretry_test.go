// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package store

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// The database goes away between the instance lock and the migration: the start tries again within its wait. An error
// that will not pass ends it at once, and without a wait there is one attempt.
func TestStartRetriesAMigrationTheDatabaseDidNotFinish(t *testing.T) {
	for _, tc := range []struct {
		name      string
		first     fakeReply // the answer to the first statement of the migration
		wait      time.Duration
		wantOK    bool
		wantTries int32
	}{
		{"connection lost", fakeReply{drop: true}, 10 * time.Second, true, 2},
		{"server shuts down", fakeReply{err: [2]string{"57P01", "terminating connection"}}, 10 * time.Second, true, 2},
		{"no right to create", fakeReply{err: [2]string{"42501", "permission denied"}}, 10 * time.Second, false, 1},
		{"disk full", fakeReply{err: [2]string{"53100", "no space left"}}, 10 * time.Second, false, 1},
		{"no wait", fakeReply{drop: true}, 0, false, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var tries atomic.Int32
			f := newFakePG(t, func(q string) fakeReply {
				switch {
				case strings.Contains(q, "CREATE TABLE IF NOT EXISTS schema_version"):
					if tries.Add(1) == 1 {
						return tc.first
					}
				case strings.Contains(q, "MAX(version)"):
					return fakeReply{cols: []string{"v"}, oids: []uint32{20}, rows: [][]any{{fmt.Sprint(migrationCount())}}}
				}
				return lockScript(q)
			})
			start := time.Now()
			st, err := OpenPostgres(context.Background(), PostgresOptions{Wait: tc.wait, LockWait: time.Second, OnLockLost: func(error) {},
				URL: "postgres://u:pw@" + f.host + ":" + f.port + "/d?sslmode=disable&default_query_exec_mode=simple_protocol"})
			if err == nil {
				st.Close()
			}
			if (err == nil) != tc.wantOK || tries.Load() != tc.wantTries {
				t.Errorf("%v after %d tries, want success %v after %d", err, tries.Load(), tc.wantOK, tc.wantTries)
			}
			if d := time.Since(start); d > 5*time.Second {
				t.Errorf("took %v", d)
			}
		})
	}
}

func openFake(f *fakePG, wait time.Duration) error {
	st, err := OpenPostgres(context.Background(), PostgresOptions{Wait: wait, LockWait: time.Second, OnLockLost: func(error) {},
		URL: "postgres://u:pw@" + f.host + ":" + f.port + "/d?sslmode=disable&default_query_exec_mode=simple_protocol"})
	if err == nil {
		st.Close()
	}
	return err
}

// The wait for the database is one: what connecting used is not there for the migration again.
func TestMigrationSharesTheWaitWithConnecting(t *testing.T) {
	var tries, pings atomic.Int32
	f := newFakePG(t, func(q string) fakeReply {
		switch {
		case strings.Contains(q, "ping"):
			if pings.Add(1) == 1 {
				time.Sleep(2 * time.Second)
			}
		case strings.Contains(q, "CREATE TABLE IF NOT EXISTS schema_version"):
			tries.Add(1)
			return fakeReply{drop: true}
		}
		return lockScript(q)
	})
	if err := openFake(f, 3*time.Second); err == nil {
		t.Fatal("started without a schema")
	}
	if pings.Load() == 0 {
		t.Fatal("the test needs a slow first connection")
	}
	if n := tries.Load(); n > 2 { // one second is left: now and once more; a fresh wait would give four
		t.Errorf("%d tries of the migration", n)
	}
}

// The database goes away right after the migration, when the start writes its holder value.
func TestStartRetriesTheHolderValue(t *testing.T) {
	var tries atomic.Int32
	f := newFakePG(t, func(q string) fakeReply {
		switch {
		case strings.Contains(q, holderSetting) && strings.Contains(q, "INSERT"):
			if tries.Add(1) == 1 {
				return fakeReply{drop: true}
			}
		case strings.Contains(q, "MAX(version)"):
			return fakeReply{cols: []string{"v"}, oids: []uint32{20}, rows: [][]any{{fmt.Sprint(migrationCount())}}}
		}
		return lockScript(q)
	})
	buf := logInto(t)
	if err := openFake(f, 10*time.Second); err != nil || tries.Load() != 2 {
		t.Errorf("%v after %d tries", err, tries.Load())
	}
	if strings.Contains(buf.String(), "schema") || !strings.Contains(buf.String(), "could not be recorded") {
		t.Errorf("the log blames the wrong step: %s", buf)
	}
}

// logInto sends the program log to a buffer.
func logInto(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	old := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(old) })
	return &buf
}

// A migration that ran out of time is not reported as a lost connection, and the log keeps the error itself, also
// when there is no other try, and not more often than every five seconds when there are.
func TestFailedStepOfTheStartIsLoggedWithItsError(t *testing.T) {
	buf, d := logInto(t), connDesc{Host: "h"}
	step := func() error {
		return d.wentAway("the schema could not be brought up to date", fmt.Errorf("migration 14: %w", context.DeadlineExceeded))
	}
	err := retryConnect(context.Background(), 0, d, step)
	if err == nil || !strings.Contains(err.Error(), "took too long") || strings.Contains(err.Error(), "lost") {
		t.Errorf("error: %v", err)
	}
	if n := strings.Count(buf.String(), "migration 14: context deadline exceeded"); n != 1 {
		t.Errorf("%d lines in the log: %q", n, buf)
	}
	buf.Reset()
	retryConnect(context.Background(), 2500*time.Millisecond, d, step)
	if n := strings.Count(buf.String(), "migration 14"); n != 2 { // the first try, and the end
		t.Errorf("%d lines for 2.5 s: %s", n, buf)
	}
}

// The database restarts during the start and another commander that waited gets the lock: this start ends with the
// usual error and touches nothing any more. An old session of its own that the server still keeps is no reason to end.
func TestRetryOfTheStartNeedsTheLock(t *testing.T) {
	const theirs, ours = "2026-12-21 11:00:00+00", "2026-12-21 10:00:00.123456+00"
	for _, tc := range []struct {
		name, at           string // the statement at which the database goes away
		pid, start         string // who has the lock then
		wantOK             bool
		migrations, writes int32
	}{
		{"at the holder value", holderSetting, "777", theirs, false, 1, 1},
		{"in the migration", "CREATE TABLE IF NOT EXISTS schema_version", "777", theirs, false, 1, 0},
		{"our own old session has it", holderSetting, "999", ours, true, 2, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logInto(t)
			var migrations, writes atomic.Int32
			var held, gone atomic.Bool
			var f *fakePG
			f = newFakePG(t, func(q string) fakeReply {
				if strings.Contains(q, "CREATE TABLE IF NOT EXISTS schema_version") {
					migrations.Add(1)
				}
				if strings.Contains(q, holderSetting) && strings.Contains(q, "INSERT") {
					writes.Add(1)
				}
				switch {
				case strings.Contains(q, tc.at) && gone.CompareAndSwap(false, true):
					held.Store(true)
					f.dropConns()
					return fakeReply{drop: true}
				case strings.Contains(q, "pg_try_advisory_lock") && held.Load():
					return fakeReply{cols: []string{"l"}, oids: []uint32{16}, rows: [][]any{{"f"}}}
				case strings.Contains(q, "pg_locks"):
					return fakeReply{cols: []string{"pid", "start"}, oids: []uint32{23, 1184}, rows: [][]any{{tc.pid, tc.start}}}
				case strings.Contains(q, "pg_terminate_backend"):
					held.Store(false)
					return fakeReply{cols: []string{"t"}, oids: []uint32{16}, rows: [][]any{{"t"}}}
				case strings.Contains(q, "MAX(version)"):
					return fakeReply{cols: []string{"v"}, oids: []uint32{20}, rows: [][]any{{fmt.Sprint(migrationCount())}}}
				}
				return lockScript(q)
			})
			err := openFake(f, 10*time.Second)
			if tc.wantOK && err != nil || !tc.wantOK && !errors.Is(err, errInstanceHeld) {
				t.Errorf("the start ended with %v", err)
			}
			if migrations.Load() != tc.migrations || writes.Load() != tc.writes {
				t.Errorf("%d migrations and %d writes of the holder value, want %d and %d", migrations.Load(), writes.Load(), tc.migrations, tc.writes)
			}
		})
	}
}
