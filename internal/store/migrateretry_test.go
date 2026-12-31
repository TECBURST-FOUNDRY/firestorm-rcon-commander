// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package store

import (
	"context"
	"fmt"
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
