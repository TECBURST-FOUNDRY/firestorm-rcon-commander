// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package store

import (
	"bytes"
	"context"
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
	if err := openFake(f, 10*time.Second); err != nil || tries.Load() != 2 {
		t.Errorf("%v after %d tries", err, tries.Load())
	}
}

// A migration that ran out of time is not reported as a lost connection, and the log keeps the error itself.
func TestMigrationThatTookTooLongSaysSo(t *testing.T) {
	var buf bytes.Buffer
	old := log.Writer()
	log.SetOutput(&buf)
	defer log.SetOutput(old)
	err := connDesc{Host: "h"}.lostWhileMigrating(fmt.Errorf("migration 14: %w", context.DeadlineExceeded))
	if err == nil || !strings.Contains(err.Error(), "took too long") || strings.Contains(err.Error(), "lost") {
		t.Errorf("error: %v", err)
	}
	if !strings.Contains(buf.String(), "migration 14: context deadline exceeded") {
		t.Errorf("log: %q", buf.String())
	}
}
