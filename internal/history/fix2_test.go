// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package history

import (
	"bytes"
	"fmt"
	"log"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/gamelog"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

// fastRetry makes the wait of the writer for a database that is away short.
func fastRetry(t *testing.T) {
	t.Helper()
	old := trackRetryFirst
	trackRetryFirst = 10 * time.Millisecond
	t.Cleanup(func() { trackRetryFirst = old })
}

// logged collects the program log of a test.
func logged(t *testing.T) *lockedBuf {
	t.Helper()
	b := &lockedBuf{}
	log.SetOutput(b)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return b
}

type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func enter(pid string) gamelog.Event {
	return gamelog.Event{Kind: gamelog.KindEnter, PlayerID: pid, Name: "P" + pid, IP: "1.1.1.1"}
}

// Review 2, F12: a database that is away does not make the writer lose the events: it keeps the first one, waits,
// and writes everything in order when the database answers again. An exit that was lost would leave the session
// open until the next restart.
func TestPlayerEventsWaitForADatabaseThatIsAway(t *testing.T) {
	fastRetry(t)
	st, _ := storetest.Open(t.TempDir())
	defer st.Close()
	r, _ := New(st)
	defer r.Close()
	storetest.FailTable(t, st, "player_sessions")
	t0 := time.Date(2026, 12, 21, 8, 0, 0, 0, time.UTC)
	r.TrackAsync("s1", enter("7"), t0)
	r.TrackAsync("s1", gamelog.Event{Kind: gamelog.KindExit, PlayerID: "7"}, t0.Add(time.Minute))
	r.TrackAsync("s1", enter("8"), t0.Add(2*time.Minute))
	time.Sleep(200 * time.Millisecond) // the database is away: nothing is written, nothing is dropped
	storetest.Heal(st)
	r.Wait()
	got, total, err := r.Search("s1", "", 10, 0)
	if err != nil || total != 2 {
		t.Fatalf("%d sessions, want 2: %+v %v", total, got, err)
	}
	for _, s := range got {
		switch s.PlayerID {
		case "7":
			if s.LeftAt == nil {
				t.Errorf("the exit of player 7 was lost: the session stays open")
			}
		case "8":
			if s.LeftAt != nil {
				t.Errorf("player 8 is on the server")
			}
		}
	}
}

// Review 2, F12: the queue stays bounded while the database is away; what does not fit is counted and logged once,
// when the database works again (not once per event, not once per interval while it is away).
func TestDroppedEventsAreLoggedOnceWhenTheDatabaseIsBack(t *testing.T) {
	fastRetry(t)
	st, _ := storetest.Open(t.TempDir())
	defer st.Close()
	r, _ := New(st)
	defer r.Close()
	out := logged(t)
	storetest.FailTable(t, st, "player_sessions")
	t0 := time.Date(2026, 12, 21, 8, 0, 0, 0, time.UTC)
	const sent = trackQueue + 500
	for i := 0; i < sent; i++ {
		r.TrackAsync("s1", enter(fmt.Sprint(i%900000)), t0)
	}
	time.Sleep(100 * time.Millisecond)
	if s := out.String(); strings.Contains(s, "dropped") {
		t.Errorf("the loss was logged while the database is still away: %s", s)
	}
	storetest.Heal(st)
	r.Wait()
	lines := 0
	for _, l := range strings.Split(out.String(), "\n") {
		if strings.Contains(l, "dropped") {
			lines++
			if !strings.Contains(l, "history:") {
				t.Errorf("unexpected line %q", l)
			}
		}
	}
	if lines != 1 {
		t.Errorf("%d lines about dropped events, want 1:\n%s", lines, out.String())
	}
	if strings.Contains(out.String(), "was not recorded") {
		t.Errorf("a line for every event that could not be written:\n%.500s", out.String())
	}
}

// Review 2, F12: CloseAbsent goes through the same queue as the joins and leaves, in order: a join queued before it
// is written before it runs, and a database that hangs does not hold the poll of the players.
func TestCloseAbsentRunsInOrderWithTheEvents(t *testing.T) {
	st, _ := storetest.Open(t.TempDir())
	defer st.Close()
	r, _ := New(st)
	defer r.Close()
	t0 := time.Date(2026, 12, 21, 8, 0, 0, 0, time.UTC)
	r.TrackAsync("s1", enter("7"), t0)
	r.TrackAsync("s1", enter("8"), t0)
	r.CloseAbsent("s1", map[string]Who{"8": {}}, t0.Add(time.Minute), time.Time{}) // 7 is not in the list any more
	r.Wait()
	got, _, _ := r.Search("s1", "", 10, 0)
	for _, s := range got {
		if (s.PlayerID == "7") != (s.LeftAt != nil) {
			t.Errorf("player %s: left %v", s.PlayerID, s.LeftAt)
		}
	}
	if len(got) != 2 {
		t.Fatalf("%+v", got)
	}
}

func TestCloseAbsentDoesNotWaitForTheDatabase(t *testing.T) {
	st, _ := storetest.Open(t.TempDir())
	defer st.Close()
	r, _ := New(st)
	t0 := time.Date(2026, 12, 21, 8, 0, 0, 0, time.UTC)
	r.Track("s1", enter("7"), t0)
	release := storetest.Hang(t, st, func(q string) bool { return strings.Contains(q, "player_sessions") })
	done := make(chan struct{})
	go func() { r.CloseAbsent("s1", map[string]Who{}, t0, time.Time{}); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("CloseAbsent waits for the database")
	}
	release()
	r.Close()
}

// Review 2, F13: the drain at shutdown has a total limit: a database that is slow does not keep the program from
// stopping for as many statement deadlines as there are queued events.
func TestCloseStopsDrainingAfterTheLimit(t *testing.T) {
	fastRetry(t)
	old := closeLimit
	closeLimit = 150 * time.Millisecond
	defer func() { closeLimit = old }()
	st, _ := storetest.Open(t.TempDir())
	defer st.Close()
	r, _ := New(st)
	out := logged(t)
	// every statement takes 20 ms and fails: a database that is slow and then gives up
	storetest.Fail(t, st, func(q string) bool {
		if strings.Contains(q, "player_sessions") {
			time.Sleep(20 * time.Millisecond)
			return true
		}
		return false
	})
	t0 := time.Date(2026, 12, 21, 8, 0, 0, 0, time.UTC)
	for i := 0; i < 200; i++ {
		r.TrackAsync("s1", enter(fmt.Sprint(i)), t0)
	}
	start := time.Now()
	r.Close()
	if d := time.Since(start); d > 1500*time.Millisecond {
		t.Errorf("Close took %v with a limit of %v for the drain (200 events at 20 ms: 4 s without it)", d, closeLimit)
	}
	if !strings.Contains(out.String(), "dropped") {
		t.Errorf("the events given up at shutdown are not counted in the log:\n%.400s", out.String())
	}
}

// Review 2, F17: search text the database cannot hold (NUL, invalid UTF-8) finds nothing, without asking the database
// (PostgreSQL would answer 22021 and the request 500).
func TestSearchTextTheDatabaseCannotHoldFindsNothing(t *testing.T) {
	st, _ := storetest.Open(t.TempDir())
	defer st.Close()
	r, _ := New(st)
	defer r.Close()
	r.Track("s1", enter("7"), time.Date(2026, 12, 21, 8, 0, 0, 0, time.UTC))
	storetest.FailTable(t, st, "player_sessions") // a query would fail: none must be made
	for _, q := range []string{"P\x007", "P\xff7"} {
		got, total, err := r.Search("s1", q, 10, 0)
		if err != nil || total != 0 || len(got) != 0 {
			t.Errorf("%q: %v %d %v", q, got, total, err)
		}
	}
}

// Review 2, F16: the search of the history has a limit of its own (a big history is slow, and the 10 seconds of any
// other statement are too short for it): 30 seconds for the whole search, both statements.
func TestHistorySearchHasItsOwnLimit(t *testing.T) {
	if searchTimeout != 30*time.Second {
		t.Fatalf("the limit of the search is %v", searchTimeout)
	}
	old := searchTimeout
	searchTimeout = 200 * time.Millisecond
	defer func() { searchTimeout = old }()
	st, _ := storetest.Open(t.TempDir())
	defer st.Close()
	r, _ := New(st)
	defer r.Close()
	release := storetest.Hang(t, st, func(q string) bool { return strings.Contains(q, "player_sessions") })
	defer release()
	done := make(chan error, 1)
	go func() { _, _, err := r.Search("s1", "x", 10, 0); done <- err }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("answered by a database that hangs")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the search has no deadline of its own")
	}
}

// Review 3: a player who joins after the list was asked for is not in it and must keep the open session.
func TestCloseAbsentKeepsAPlayerWhoJoinedAfterTheListWasAskedFor(t *testing.T) {
	st, _ := storetest.Open(t.TempDir())
	defer st.Close()
	r, _ := New(st)
	defer r.Close()
	asked := time.Date(2026, 12, 21, 8, 0, 0, 0, time.UTC)
	r.TrackAsync("s1", enter("7"), asked.Add(-time.Minute))
	r.TrackAsync("s1", enter("8"), asked.Add(100*time.Millisecond))
	r.CloseAbsent("s1", map[string]Who{}, asked, time.Time{})
	r.Wait()
	for pid, open := range map[string]bool{"7": false, "8": true} {
		if s, ok := r.Latest("s1", pid); !ok || (s.LeftAt == nil) != open {
			t.Errorf("player %s: found %v, left %v, want open %v", pid, ok, s.LeftAt, open)
		}
	}
}
