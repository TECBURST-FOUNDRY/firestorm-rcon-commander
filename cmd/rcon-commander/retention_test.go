// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/audit"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/history"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/keyfile"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

// oldHistory stores a retention of 30 days and rows that are older: finished visits and lines of the moderation log.
func oldHistory(t *testing.T, st *store.Store, visits, lines int) {
	t.Helper()
	if err := st.SetSetting(history.RetentionSetting, "30"); err != nil {
		t.Fatal(err)
	}
	old := time.Now().AddDate(0, 0, -100)
	tx, err := st.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	insert := func(n int, into, marks string, args ...any) {
		for n > 0 {
			k := min(n, 500)
			var all []any
			for range k {
				all = append(all, args...)
			}
			if _, err := tx.Exec(into+` VALUES `+strings.TrimSuffix(strings.Repeat(marks+",", k), ","), all...); err != nil {
				t.Fatal(err)
			}
			n -= k
		}
	}
	insert(visits, `INSERT INTO player_sessions(server_id,player_id,name,hwid,joined_at,left_at)`, `('s1','1','n','HW',?,?)`, store.Time(old), store.Time(old))
	insert(lines, `INSERT INTO modlog(server_id,day,ts,kind,text)`, `('s1',?,?,'chat','hi')`, old.UTC().Format("2006-01-02"), store.Time(old))
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func count(t *testing.T, st *store.Store, q string) (n int) {
	t.Helper()
	if err := st.DB.QueryRow(q).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

const (
	visitsLeft = `SELECT COUNT(*) FROM player_sessions WHERE hwid<>''`
	linesLeft  = `SELECT COUNT(*) FROM modlog`
)

// audited returns the rows the audit entries of the clean-up name together.
func audited(t *testing.T, st *store.Store) (sum int) {
	t.Helper()
	rows, err := st.DB.Query(`SELECT detail FROM audit WHERE action=?`, audit.IdentifiersPurged)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			t.Fatal(err)
		}
		first, _, _ := strings.Cut(d, " ")
		n, err := strconv.Atoi(first)
		if err != nil {
			t.Fatalf("detail %q", d)
		}
		sum += n
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return sum
}

// A stop in the middle of the clean-up ends it after the batch under way, and the audit log says what was removed.
func TestStopDuringTheCleanUpIsAudited(t *testing.T) {
	const visits, lines = 1200, 3500
	// two batches of the part that is stopped (250 visits, 1000 lines); all visits are done before the lines
	for part, want := range map[string]int{"UPDATE player_sessions": 2 * 250, "DELETE FROM modlog": visits + 2*1000} {
		t.Run(part, func(t *testing.T) {
			st, err := storetest.Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			hist, err := history.New(st)
			if err != nil {
				t.Fatal(err)
			}
			defer hist.Close()
			oldHistory(t, st, visits, lines)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var batches atomic.Int32
			storetest.Fail(t, st, func(q string) bool {
				if strings.Contains(q, part) && batches.Add(1) == 2 {
					cancel() // the second batch is on its way to the database
				}
				return false
			})
			startRetention(ctx, st, hist, audit.New(st))()
			storetest.Heal(st)
			left := count(t, st, visitsLeft) + count(t, st, linesLeft)
			removed := visits + lines - left
			if removed != want {
				t.Fatalf("%d rows removed, want %d: the batch under way ends, no other begins", removed, want)
			}
			if n := audited(t, st); n != removed {
				t.Fatalf("%d rows removed, the audit log says %d", removed, n)
			}
		})
	}
}

// The same with the whole program and a signal: it waits for the clean-up before it closes the database.
func TestProgramWaitsForTheCleanUp(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a process cannot send itself this signal on Windows")
	}
	dir := t.TempDir()
	st, err := storetest.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	const lines = 60_000
	oldHistory(t, st, 0, lines)
	manifest := httptest.NewServer(http.NotFoundHandler())
	defer manifest.Close()
	guard := keyfile.Guard
	defer func() { keyfile.Guard = guard }()

	ended := make(chan error, 1)
	go func() {
		ended <- run([]string{"127.0.0.1:0"}, dir, manifest.URL, "", options{databaseURL: storetest.DatabaseURL(dir), noBrowser: true})
	}()
	for limit := time.Now().Add(20 * time.Second); count(t, st, linesLeft) == lines; time.Sleep(time.Millisecond) {
		select {
		case err := <-ended:
			t.Fatal(fmt.Errorf("the program ended early: %w", err))
		default:
		}
		if time.Now().After(limit) {
			t.Fatal("the clean-up did not start")
		}
	}
	// another writer keeps the batch under way waiting for longer than the rest of the stop takes
	other, err := st.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if st.Postgres() { // an open transaction alone holds up nobody there: lock the rows the next batch wants
		if _, err := other.Exec(`UPDATE modlog SET kind=kind`); err != nil {
			t.Fatal(err)
		}
	}
	time.AfterFunc(time.Second, func() { _ = other.Rollback() })
	// the clean-up runs, so the program handles the signal by now
	self, err := os.FindProcess(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	if err := self.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	// an impatient second one must not end the process while the first is being handled; the batch still waits then
	time.AfterFunc(400*time.Millisecond, func() { _ = self.Signal(syscall.SIGTERM) })
	select {
	case err := <-ended:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(45 * time.Second):
		t.Fatal("the program did not stop within 45 s")
	}
	removed := lines - count(t, st, linesLeft)
	if n := audited(t, st); n != removed {
		t.Fatalf("%d rows removed, the audit log says %d", removed, n)
	}
	t.Logf("stopped after %d of %d rows", removed, lines)
}
