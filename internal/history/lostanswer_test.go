// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package history

import (
	"strings"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/gamelog"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

// A join that was stored but whose answer was lost is tried again: the retry takes the row that is there.
func TestJoinRetryAfterALostAnswerMakesNoSecondRow(t *testing.T) {
	old := trackRetryFirst
	trackRetryFirst = 20 * time.Millisecond
	defer func() { trackRetryFirst = old }()
	st, err := storetest.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	r, _ := New(st)
	defer r.Close()
	isJoin := func(q string) bool { return strings.Contains(q, "INSERT INTO player_sessions") }
	storetest.FailRows(t, st, 0, isJoin) // the row is stored, reading its id fails
	now := time.Now()
	r.TrackAsync("s1", gamelog.Event{Kind: gamelog.KindEnter, PlayerID: "5", Name: "An\x00na", IP: "1.1.1.1"}, now)
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		var n int
		if err := st.DB.QueryRow(`SELECT COUNT(*) FROM player_sessions`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n > 0 {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the test needs a stored row whose answer was lost")
		}
	}
	time.Sleep(100 * time.Millisecond) // the recorder tries again by itself while the answers are lost
	storetest.Heal(st)
	r.TrackAsync("s1", gamelog.Event{Kind: gamelog.KindExit, PlayerID: "5"}, now.Add(time.Minute))
	r.Wait()
	all, _, err := r.SearchAll("", 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 1 || all[0].LeftAt == nil {
		t.Fatalf("want one row, closed by the exit: %+v", all)
	}
}

// What the log said before a reconnect is about the person who had the number then, however late it is written.
func TestFenceLetsEventsOfBeforeItThrough(t *testing.T) {
	st, err := storetest.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	r, _ := New(st)
	defer r.Close()
	release := storetest.Hang(t, st, func(q string) bool { return strings.Contains(q, "INSERT INTO player_sessions") })
	t0 := time.Now().Add(-time.Minute)
	r.TrackAsync("s1", gamelog.Event{Kind: gamelog.KindEnter, PlayerID: "5", Name: "Alice"}, t0)
	r.TrackAsync("s1", gamelog.Event{Kind: gamelog.KindHWID, PlayerID: "5", HWID: "HW-ALICE"}, t0)
	r.Fence("s1", time.Now())
	r.TrackAsync("s1", gamelog.Event{Kind: gamelog.KindHWID, PlayerID: "5", HWID: "HW-BOB"}, time.Now())
	if r.Settled("s1") || !r.Settled("s2") {
		t.Error("Settled does not tell what waits")
	}
	release()
	r.Wait()
	if s, _ := r.Latest("s1", "5"); s.HWID != "HW-ALICE" {
		t.Errorf("hardware id %q, want HW-ALICE", s.HWID)
	}
	if !r.Settled("s1") {
		t.Error("not settled although everything is written")
	}
}
