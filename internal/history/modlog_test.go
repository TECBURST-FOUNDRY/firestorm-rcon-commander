// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package history

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

func modlogText(t *testing.T, r *Recorder) []string {
	t.Helper()
	var out []string
	rows, err := r.db.DB.Query(`SELECT text FROM modlog ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var s string
		rows.Scan(&s)
		out = append(out, s)
	}
	return out
}

// The moderation log keeps no address, hardware id or UUID, and no line of any length.
func TestModlogStoresNoIdentifiersAndCutsLongLines(t *testing.T) {
	t.Parallel()
	st, err := storetest.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	r, _ := New(st)
	now := time.Now()
	r.Log("s1", now, "player", "PLAYER | Enter; | GDI,256,Bob | from | 192.168.7.8 | hwid | mEFD82363000001A4 | UUID | a076c4156-3071-4bb0-9c2e-5e3c1f0d77aa", "")
	r.Log("s1", now, "chat", "CHAT | Say; | my ip is 10.20.30.40 ok", "")
	r.Log("s1", now, "chat", strings.Repeat("x", 3<<20), "")
	r.Close() // flushes
	got := modlogText(t, r)
	if len(got) != 3 {
		t.Fatalf("%d rows: %q", len(got), got)
	}
	for _, s := range got[:2] {
		for _, bad := range []string{"192.168.7.8", "10.20.30.40", "mEFD82363000001A4", "a076c4156"} {
			if strings.Contains(s, bad) {
				t.Fatalf("%q kept in %q", bad, s)
			}
		}
	}
	if !strings.Contains(got[0], "Bob") || !strings.Contains(got[0], "[ip]") {
		t.Fatalf("the row lost more than the identifiers: %q", got[0])
	}
	if len(got[2]) > MaxLogText {
		t.Fatalf("a line of %d bytes was stored", len(got[2]))
	}
}

// The identifier retention clears the moderation log of old rows too, including rows an earlier version wrote.
func TestPurgeIdentifiersClearsOldModlogRows(t *testing.T) {
	t.Parallel()
	st, err := storetest.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	r, _ := New(st)
	defer r.Close()
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	ins := func(at time.Time, text string) {
		if _, err := st.DB.Exec(`INSERT INTO modlog(server_id,day,ts,kind,text) VALUES('s1',?,?,'player',?)`,
			at.Format("2006-01-02"), store.Time(at), text); err != nil {
			t.Fatal(err)
		}
	}
	ins(now.AddDate(0, 0, -100), "PLAYER | Enter; | GDI,1,Old | from | 8.8.8.8 | hwid | HW1")
	ins(now.AddDate(0, 0, -2), "PLAYER | Enter; | GDI,2,New | from | [ip]")
	n, err := r.PurgeIdentifiers(now.AddDate(0, 0, -30))
	if err != nil || n != 1 {
		t.Fatalf("purged %d rows, err %v; want 1", n, err)
	}
	got := modlogText(t, r)
	if len(got) != 1 || !strings.Contains(got[0], "New") {
		t.Fatalf("modlog after the purge: %q", got)
	}
}

// FlushLog writes the queued lines now, so that a selection by the table sees every line that was logged before it.
func TestFlushLogWritesTheQueuedLines(t *testing.T) {
	t.Parallel()
	st, err := storetest.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	r, _ := New(st)
	for i := 0; i < 50; i++ {
		r.Log("s1", time.Now(), "chat", "CHAT | Say; | GDI,1,A | said: | x", "")
	}
	if err := r.FlushLog(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := modlogText(t, r); len(got) != 50 {
		t.Fatalf("%d lines written", len(got))
	}
	r.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := r.FlushLog(ctx); err != nil { // closed: Close wrote everything
		t.Fatal(err)
	}
}
