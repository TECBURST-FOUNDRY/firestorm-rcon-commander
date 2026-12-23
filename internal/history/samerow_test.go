// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package history

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/gamelog"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

// After a gap in the log CloseAbsent gets what the player list says per number. A row never gets another person's
// data: another person gets her own row; the same person keeps hers.
func TestCloseAbsentDecidesPerPersonNotPerNumber(t *testing.T) {
	cases := []struct {
		name         string
		rowName, ip  string
		now          Who
		wantRows     int  // rows of the number afterwards
		wantOldOpen  bool // the first row is still open
		wantFirstNam string
	}{
		{"same person", "Alice", "1.1.1.1", Who{"Alice", "1.1.1.1"}, 1, true, "Alice"},
		{"same address, port added", "Alice", "1.1.1.1", Who{"alice", "1.1.1.1:7777"}, 1, true, "Alice"},
		{"other name, same address", "Alice", "1.1.1.1", Who{"Bob", "1.1.1.1"}, 2, false, "Alice"},
		{"another person, other address", "Alice", "1.1.1.1", Who{"Bob", "2.2.2.2"}, 2, false, "Alice"},
		{"same name, other address", "Alice", "1.1.1.1", Who{"Alice", "2.2.2.2"}, 2, false, "Alice"},
		{"no address on the list, same name", "Alice", "1.1.1.1", Who{"Alice", ""}, 1, true, "Alice"},
		{"no address on the list, other name", "Alice", "1.1.1.1", Who{"Bob", ""}, 2, false, "Alice"},
		{"nothing known: left alone", "Alice", "1.1.1.1", Who{}, 1, true, "Alice"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			st, err := storetest.Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			r, _ := New(st)
			defer r.Close()
			t0 := time.Now().Add(-time.Hour)
			r.Track("s1", gamelog.Event{Kind: gamelog.KindEnter, PlayerID: "256", Name: c.rowName, IP: c.ip}, t0)
			r.Track("s1", gamelog.Event{Kind: gamelog.KindHWID, PlayerID: "256", HWID: "HW-1"}, t0)
			r.CloseAbsent("s1", map[string]Who{"256": c.now}, time.Now(), time.Time{})
			r.Wait()
			all, _, err := r.SearchAll("", 50, 0)
			if err != nil {
				t.Fatal(err)
			}
			if len(all) != c.wantRows {
				t.Fatalf("%d rows, want %d: %+v", len(all), c.wantRows, all)
			}
			var first, second *Session
			for k := range all {
				if all[k].JoinedAt.Before(t0.Add(time.Minute)) {
					first = &all[k]
				} else {
					second = &all[k]
				}
			}
			if first == nil || first.Name != c.wantFirstNam {
				t.Fatalf("first row %+v", first)
			}
			if (first.LeftAt == nil) != c.wantOldOpen {
				t.Errorf("first row open=%v, want %v", first.LeftAt == nil, c.wantOldOpen)
			}
			if second != nil && (second.HWID != "" || second.Name != c.now.Name || second.IP != c.now.IP || second.LeftAt != nil) {
				t.Errorf("the new person's row carries something else: %+v", *second)
			}
			// what the log says next belongs to the person who holds the number now
			r.Track("s1", gamelog.Event{Kind: gamelog.KindChangeName, PlayerID: "256", Name: "Renamed"}, time.Now())
			r.Track("s1", gamelog.Event{Kind: gamelog.KindExit, PlayerID: "256"}, time.Now())
			all, _, _ = r.SearchAll("", 50, 0)
			for _, s := range all {
				if s.LeftAt == nil {
					t.Errorf("row %d (%s) still open after the exit", s.ID, s.Name)
				}
				if c.wantRows == 2 && s.Name == "Renamed" && s.HWID != "" {
					t.Errorf("the new person's row has the old person's hwid")
				}
			}
		})
	}
}

// A visit that ended while the panel could not see the log ends when the panel last saw the server, not when it
// looked again after the outage; a time before the visit began is never used.
func TestCloseAbsentUsesTheLastTimeTheServerWasSeen(t *testing.T) {
	st, err := storetest.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	r, _ := New(st)
	defer r.Close()
	t0 := time.Now().Add(-3 * time.Hour).Truncate(time.Second)
	lost := t0.Add(time.Hour)
	r.Track("s1", gamelog.Event{Kind: gamelog.KindEnter, PlayerID: "1", Name: "Early"}, t0)
	r.Track("s1", gamelog.Event{Kind: gamelog.KindEnter, PlayerID: "2", Name: "Late"}, lost.Add(10*time.Minute)) // joined after the loss (clock oddity)
	r.CloseAbsent("s1", map[string]Who{}, time.Now(), lost)
	r.Wait()
	all, _, _ := r.SearchAll("", 10, 0)
	for _, s := range all {
		switch s.Name {
		case "Early":
			if s.LeftAt == nil || !s.LeftAt.Equal(lost) {
				t.Errorf("Early left at %v, want %v (the last time the server was seen)", s.LeftAt, lost)
			}
		case "Late":
			if s.LeftAt == nil || s.LeftAt.Before(s.JoinedAt) {
				t.Errorf("Late left at %v, before it joined at %v", s.LeftAt, s.JoinedAt)
			}
		}
	}
}

// A replacement whose commit went through but whose answer was lost is tried again: the retry finds the new row and
// does not open a second one for the same person.
func TestReplaceSessionRetryAfterALostCommitMakesNoSecondRow(t *testing.T) {
	st, err := storetest.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	r, _ := New(st)
	defer r.Close()
	t0 := time.Now().Add(-time.Hour)
	r.Track("s1", gamelog.Event{Kind: gamelog.KindEnter, PlayerID: "256", Name: "Alice", IP: "1.1.1.1"}, t0)
	r.Wait()
	now := Who{"Bob", "2.2.2.2"}
	storetest.FailCommit(t, st)
	r.CloseAbsent("s1", map[string]Who{"256": now}, time.Now(), time.Time{})
	time.Sleep(300 * time.Millisecond) // the recorder tries again by itself while the answers are lost
	storetest.Heal(st)
	r.CloseAbsent("s1", map[string]Who{"256": now}, time.Now(), time.Time{})
	r.Wait()
	all, _, err := r.SearchAll("", 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 {
		t.Fatalf("%d rows, want 2 (Alice closed, Bob open): %+v", len(all), all)
	}
	r.Track("s1", gamelog.Event{Kind: gamelog.KindExit, PlayerID: "256"}, time.Now())
	all, _, _ = r.SearchAll("", 50, 0)
	for _, s := range all {
		if s.LeftAt == nil {
			t.Errorf("row %d (%s) is still open after the exit", s.ID, s.Name)
		}
	}
}

// After the log was connected again, what it says about a number does not go into a session opened before that:
// the number may belong to somebody else, whom the player list has not shown yet. A session opened after it, and
// everything once the list was seen, is written as usual.
func TestFenceHoldsBackIdentifiersForOlderSessions(t *testing.T) {
	st, err := storetest.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	r, _ := New(st)
	defer r.Close()
	t0 := time.Now().Add(-time.Hour)
	r.Track("s1", gamelog.Event{Kind: gamelog.KindEnter, PlayerID: "256", Name: "Alice", IP: "1.1.1.1"}, t0)
	r.Track("s1", gamelog.Event{Kind: gamelog.KindEnter, PlayerID: "257", Name: "Carl", IP: "3.3.3.3"}, t0)
	r.Fence("s1", time.Now())
	r.TrackAsync("s1", gamelog.Event{Kind: gamelog.KindHWID, PlayerID: "256", HWID: "HW-BOB"}, time.Now())
	r.TrackAsync("s1", gamelog.Event{Kind: gamelog.KindChangeName, PlayerID: "256", Name: "Bob"}, time.Now())
	r.TrackAsync("s1", gamelog.Event{Kind: gamelog.KindEnter, PlayerID: "258", Name: "Dora", IP: "4.4.4.4"}, time.Now())
	r.TrackAsync("s1", gamelog.Event{Kind: gamelog.KindHWID, PlayerID: "258", HWID: "HW-DORA"}, time.Now())
	r.Wait()
	if s, _ := r.Latest("s1", "256"); s.HWID != "" || s.Name != "Alice" {
		t.Errorf("Alice's row took what the log said of the number: %+v", s)
	}
	if s, _ := r.Latest("s1", "258"); s.HWID != "HW-DORA" {
		t.Errorf("a session opened after the fence lost its identifiers: %+v", s)
	}
	// the list says Bob holds 256: his own row, and what the log says afterwards goes there
	r.CloseAbsent("s1", map[string]Who{"256": {"Bob", "2.2.2.2"}, "257": {"Carl", "3.3.3.3"}, "258": {"Dora", "4.4.4.4"}}, time.Now(), time.Time{})
	r.TrackAsync("s1", gamelog.Event{Kind: gamelog.KindHWID, PlayerID: "257", HWID: "HW-CARL"}, time.Now())
	r.Wait()
	if s, _ := r.Latest("s1", "256"); s.Name != "Bob" || s.HWID != "" {
		t.Errorf("Bob's row: %+v", s)
	}
	if s, _ := r.Latest("s1", "257"); s.HWID != "HW-CARL" {
		t.Errorf("after the list was seen the log writes again: %+v", s)
	}
}

// Fence is called by the goroutine that reads the game's log and enforces the bans: it must not wait while a statement
// of the history runs (mu is held during it).
func TestFenceDoesNotWaitForTheDatabase(t *testing.T) {
	st, err := storetest.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	r, err := New(st)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	r.mu.Lock() // a statement that hangs
	defer r.mu.Unlock()
	done := make(chan struct{})
	go func() { r.Fence("s1", time.Now()); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Fence waited for the lock held during database statements")
	}
}

// Settle returns once the events queued before it are in the table, and gives up at the end of its context.
func TestSettleWaitsForTheQueuedEvents(t *testing.T) {
	st, err := storetest.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	r, _ := New(st)
	defer r.Close()
	r.TrackAsync("s1", gamelog.Event{Kind: gamelog.KindEnter, PlayerID: "4", Name: "Quill", IP: "203.0.113.4", UUID: "uuid-quill"}, time.Now())
	if err := r.Settle(context.Background()); err != nil {
		t.Fatal(err)
	}
	var n int
	st.DB.QueryRow(`SELECT COUNT(*) FROM player_sessions WHERE uuid='uuid-quill'`).Scan(&n)
	if n != 1 {
		t.Fatalf("the join is not written: %d", n)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	release := storetest.Hang(t, st, func(q string) bool { return strings.Contains(q, "player_sessions") })
	defer release()
	r.TrackAsync("s1", gamelog.Event{Kind: gamelog.KindEnter, PlayerID: "5", Name: "Reed", IP: "203.0.113.5"}, time.Now())
	if err := r.Settle(ctx); err == nil {
		t.Fatal("Settle waited for a database that does not answer")
	}
}
