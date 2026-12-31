// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package history

import (
	"context"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

func TestPurgeIdentifiersKeepsTheRowAndEverythingElse(t *testing.T) {
	t.Parallel()
	st, err := storetest.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	r, _ := New(st)
	defer r.Close()
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	ins := func(pid, joined string, left any) {
		if _, err := st.DB.Exec(`INSERT INTO player_sessions(server_id,player_id,name,team,ip,hwid,uuid,steam_id,joined_at,left_at) VALUES('s1',?,?,'GDI','1.2.3.4','HW','UU','ST',?,?)`,
			pid, "n"+pid, joined, left); err != nil {
			t.Fatal(err)
		}
	}
	ins("old", store.Time(now.AddDate(0, 0, -100)), store.Time(now.AddDate(0, 0, -100).Add(time.Hour)))
	ins("recent", store.Time(now.AddDate(0, 0, -5)), store.Time(now.AddDate(0, 0, -5).Add(time.Hour)))
	ins("open-old", store.Time(now.AddDate(0, 0, -100)), nil) // still on the server (stale row): not purged
	if _, err := st.DB.Exec(`INSERT INTO bans(name,ip,hwid,reason,created_at) VALUES('b','9.9.9.9','HWB','r',?)`, store.Time(now.AddDate(0, 0, -400))); err != nil {
		t.Fatal(err)
	}
	n, err := r.PurgeIdentifiers(now.AddDate(0, 0, -30))
	if err != nil || n != 1 {
		t.Fatalf("purged %d rows, err %v; want 1", n, err)
	}
	var ip, hw, uu, ss, name, team, joined string
	st.DB.QueryRow(`SELECT ip,hwid,uuid,steam_id,name,team,joined_at FROM player_sessions WHERE player_id='old'`).Scan(&ip, &hw, &uu, &ss, &name, &team, &joined)
	if ip != "" || hw != "" || uu != "" || ss != "" {
		t.Fatalf("identifiers kept: %q %q %q %q", ip, hw, uu, ss)
	}
	if name != "nold" || team != "GDI" || joined == "" {
		t.Fatalf("the rest of the row changed: %q %q %q", name, team, joined)
	}
	for _, pid := range []string{"recent", "open-old"} {
		st.DB.QueryRow(`SELECT ip FROM player_sessions WHERE player_id=?`, pid).Scan(&ip)
		if ip != "1.2.3.4" {
			t.Fatalf("%s lost its ip", pid)
		}
	}
	var banIP string
	st.DB.QueryRow(`SELECT ip FROM bans`).Scan(&banIP)
	if banIP != "9.9.9.9" {
		t.Fatal("a ban lost its identifier")
	}
	if n, _ := r.PurgeIdentifiers(now.AddDate(0, 0, -30)); n != 0 {
		t.Fatalf("second run purged %d", n)
	}
}

func TestRunRetentionPurgesAtStartAndReportsTheCount(t *testing.T) {
	t.Parallel()
	st, err := storetest.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	r, _ := New(st)
	defer r.Close()
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	old := store.Time(now.AddDate(0, 0, -50))
	for _, id := range []string{"a", "b"} {
		st.DB.Exec(`INSERT INTO player_sessions(server_id,player_id,name,ip,hwid,joined_at,left_at) VALUES('s',?,?,'1.1.1.1','HW',?,?)`, id, id, old, old)
	}
	type got struct{ rows, days int }
	ch := make(chan got, 4)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var days atomic.Int32
	go r.RunRetention(ctx, 10*time.Millisecond, func() time.Time { return now }, func() int { return int(days.Load()) }, func(rows, d int) { ch <- got{rows, d} })
	select {
	case g := <-ch:
		t.Fatalf("a retention of 0 days (keep forever) purged: %+v", g)
	case <-time.After(60 * time.Millisecond):
	}
	days.Store(30) // read on every run
	select {
	case g := <-ch:
		if g.rows != 2 || g.days != 30 {
			t.Fatalf("%+v", g)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no purge after the retention was set")
	}
}

// The clean-up of the moderation log finds the old rows through the index and deletes them in batches: a failure in the
// second one leaves the first deleted and counted, and the next run does the rest.
func TestPurgeOfTheLogUsesTheIndexAndBatches(t *testing.T) {
	st, err := storetest.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	r, _ := New(st)
	defer r.Close()
	if plan := planOf(t, st, purgeLogSQL, "2026-01-01T00:00:00Z", logPurgeBatch); !strings.Contains(plan, "modlog_ts") {
		t.Errorf("plan:\n%s", plan)
	}
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	const old, recent = 2*logPurgeBatch + 10, 5
	tx, err := st.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for i := range old + recent {
		ts := now
		if i < old {
			ts = now.AddDate(0, 0, -100)
		}
		if _, err := tx.Exec(`INSERT INTO modlog(server_id,day,ts,kind,text) VALUES('s1',?,?,'chat','hi')`, ts.Format("2006-01-02"), store.Time(ts)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	left := func() (n int) {
		if err := st.DB.QueryRow(`SELECT COUNT(*) FROM modlog`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	storetest.FailNth(t, st, 2, func(q string) bool { return strings.Contains(q, "DELETE FROM modlog") })
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	reported := 0
	r.RunRetention(ctx, time.Hour, func() time.Time { return now }, func() int { return 30 }, func(rows, _ int) {
		reported += rows
		cancel() // only the run at the start
	})
	storetest.Heal(st)
	if reported != logPurgeBatch || left() != old+recent-logPurgeBatch {
		t.Fatalf("second batch failed: %d reported, %d left", reported, left())
	}
	if n, err := r.PurgeIdentifiers(now.AddDate(0, 0, -30)); err != nil || n != old-logPurgeBatch || left() != recent {
		t.Fatalf("next run: %d deleted, %d left, %v", n, left(), err)
	}
}

// The identifiers go in batches found through the index by the end of the visit, each behind the one before: visits
// that ended at the same moment are not skipped, a cleared one is not picked again, an open one stays as it is.
func TestPurgeOfTheIdentifiersWalksTheIndexInBatches(t *testing.T) {
	st, err := storetest.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	r, _ := New(st)
	defer r.Close()
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	old := store.Time(now.AddDate(0, 0, -100))
	plan := planOf(t, st, identBatchSQL, store.Time(now), old, 5, identPurgeBatch)
	if !strings.Contains(plan, "player_sessions_left") {
		t.Errorf("plan:\n%s", plan)
	}
	if !storetest.OnPostgres() && !strings.Contains(plan, "left_at>") { // the position is a bound of the search, not a filter
		t.Errorf("plan:\n%s", plan)
	}
	const finished, open = 2*identPurgeBatch + 10, 3
	tx, err := st.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for i := range finished + open {
		var left any = old
		if i >= finished {
			left = nil
		}
		if _, err := tx.Exec(`INSERT INTO player_sessions(server_id,player_id,name,hwid,joined_at,left_at) VALUES('s1',?,'n','HW',?,?)`, strconv.Itoa(i), old, left); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	kept := func() (n int) {
		if err := st.DB.QueryRow(`SELECT COUNT(*) FROM player_sessions WHERE hwid<>''`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	storetest.FailNth(t, st, 2, func(q string) bool { return strings.Contains(q, "UPDATE player_sessions") })
	n, err := r.PurgeIdentifiers(now.AddDate(0, 0, -30))
	storetest.Heal(st)
	if err == nil || n != identPurgeBatch || kept() != finished+open-n {
		t.Fatalf("second batch failed: %d cleared, %d kept, %v", n, kept(), err)
	}
	if n, err := r.PurgeIdentifiers(now.AddDate(0, 0, -30)); err != nil || n != finished-identPurgeBatch || kept() != open {
		t.Fatalf("next run: %d cleared, %d kept, %v", n, kept(), err)
	}
}

// A database that hangs does not hold the clean-up, and with it the stop of the program, for longer than the grace.
func TestPurgeEndsOnAHangingDatabase(t *testing.T) {
	grace := purgeGrace
	purgeGrace = 20 * time.Millisecond
	defer func() { purgeGrace = grace }()
	st, err := storetest.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	r, _ := New(st)
	defer r.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	storetest.Hang(t, st, func(q string) bool {
		if strings.Contains(q, "DELETE FROM modlog") {
			cancel()
			return true
		}
		return false
	})
	ended := make(chan error, 1)
	go func() { _, err := r.purge(ctx, time.Now()); ended <- err }()
	select {
	case err := <-ended:
		if err == nil {
			t.Fatal("no error")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the clean-up still waits for the database")
	}
}

// The gap after a slow batch is long enough for a writer that asks for SQLite's lock every 100 ms.
func TestPurgePauseGrowsWithTheBatch(t *testing.T) {
	for batch, want := range map[time.Duration]time.Duration{
		time.Millisecond: minPurgePause, 60 * time.Millisecond: 60 * time.Millisecond, 3 * time.Second: maxPurgePause,
	} {
		if got := purgePause(batch); got != want {
			t.Errorf("after %s: %s, want %s", batch, got, want)
		}
	}
	if maxPurgePause <= 100*time.Millisecond {
		t.Error("a waiting writer can miss the longest pause")
	}
}
