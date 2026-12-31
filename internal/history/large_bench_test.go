// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package history

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

// BenchmarkLargeHistory measures what reads or cleans a large history: 500,000 visits of 50,000 computers on 20
// servers, every tenth computer under two names, and as many lines in the moderation log. It is no part of the normal
// suite and takes about a minute:
//
//	go test -v -run '^$' -bench LargeHistory -benchtime 5x ./internal/history
func BenchmarkLargeHistory(b *testing.B) {
	dir := b.TempDir()
	st, err := storetest.Open(dir)
	if err != nil {
		b.Fatal(err)
	}
	const visits, computers, servers = 500_000, 50_000, 20
	now := time.Now()
	hwid := func(c int) string { return fmt.Sprintf("HWID%036X", c*7919) }
	tx, err := st.DB.Begin()
	if err != nil {
		b.Fatal(err)
	}
	insert := func(table, cols, marks string, row func(i int) []any) {
		for lo := 0; lo < visits; lo += 1000 {
			var args []any
			for i := lo; i < lo+1000; i++ {
				args = append(args, row(i)...)
			}
			if _, err := tx.Exec(`INSERT INTO `+table+`(`+cols+`) VALUES `+strings.TrimSuffix(strings.Repeat(marks+",", 1000), ","), args...); err != nil {
				b.Fatal(err)
			}
		}
	}
	insert("player_sessions", "server_id,player_id,name,team,ip,hwid,uuid,steam_id,joined_at,left_at", "(?,?,?,?,?,?,?,?,?,?)", func(i int) []any {
		c, visit := i*7%computers, i/computers // 7 is coprime to the number of computers: each comes back every 50,000 visits
		name := fmt.Sprint("Player", c)
		if c%10 == 0 && visit%3 == 1 {
			name = fmt.Sprint("Smurf", c)
		}
		at := now.Add(time.Duration(i-visits) * time.Minute)
		return []any{fmt.Sprintf("srv-%02d", (c+visit)%servers), fmt.Sprint(i % 64), name, "GDI", fmt.Sprintf("10.%d.%d.%d", c>>16, c>>8&255, c&255), hwid(c),
			fmt.Sprintf("UUID%032X", c), fmt.Sprintf("0x01100001%08X", c), store.Time(at), store.Time(at.Add(30 * time.Minute))}
	})
	insert("modlog", "server_id,day,ts,kind,text", "(?,?,?,'chat',?)", func(i int) []any {
		at := now.AddDate(-1, 0, 0).Add(time.Duration(i-visits) * time.Minute) // older than every visit
		return []any{fmt.Sprintf("srv-%02d", i%servers), at.UTC().Format("2006-01-02"), store.Time(at), "a line of the chat, about as long as most of them are"}
	})
	if err := tx.Commit(); err != nil {
		b.Fatal(err)
	}
	// the update of a commander from schema version 12: how long the start takes to build the indexes
	for _, q := range []string{`DROP INDEX modlog_ts`, `DROP INDEX player_sessions_hwid`, `ALTER TABLE servers DROP COLUMN password_enc`, `DELETE FROM schema_version WHERE version > 12`} {
		if _, err := st.DB.Exec(q); err != nil {
			b.Fatal(err)
		}
	}
	st.Close()
	start := time.Now()
	if st, err = storetest.Open(dir); err != nil {
		b.Fatal(err)
	}
	b.Logf("migration of %d visits and %d log lines: %v", visits, visits, time.Since(start))
	r, _ := New(st)
	defer func() { r.Close(); st.Close() }()
	var allowed, online []string
	for i := range servers {
		allowed = append(allowed, fmt.Sprintf("srv-%02d", i))
	}
	for i := range 64 {
		online = append(online, hwid(i*37))
	}
	shared := func(name string, q SharedQuery) {
		b.Run(name, func(b *testing.B) {
			for b.Loop() {
				if rows, total, err := r.SharedHardware(b.Context(), q); err != nil || total == 0 || len(rows) == 0 {
					b.Fatalf("%d rows, %d computers, %v", len(rows), total, err)
				}
			}
		})
	}
	shared("list", SharedQuery{All: true, Allowed: allowed})
	shared("names-of-a-full-server", SharedQuery{HWIDs: online, Allowed: allowed, Limit: MaxLimit})
	purge := func(what string, before time.Time) {
		// somebody else writes meanwhile: the longest wait is how long the clean-up held the writer
		done, waited := make(chan struct{}), make(chan time.Duration)
		go func() {
			longest := time.Duration(0)
			for {
				select {
				case <-done:
					waited <- longest
					return
				case <-time.After(5 * time.Millisecond):
					start := time.Now()
					if err := st.SetSetting("bench", "x"); err != nil {
						b.Error(err)
					}
					longest = max(longest, time.Since(start))
				}
			}
		}()
		start := time.Now()
		n, err := r.PurgeIdentifiers(before)
		took := time.Since(start)
		close(done)
		if longest := <-waited; err != nil {
			b.Error(err)
		} else {
			b.Logf("purge of %s: %d rows in %v, another writer waited %v at most", what, n, took, longest)
		}
	}
	purge("nothing", now.AddDate(-5, 0, 0))
	purge("the whole log", now.AddDate(-1, 0, 0))
	purge("the identifiers of half the visits", now.Add(-visits/2*time.Minute))
}
