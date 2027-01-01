// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package instance

import (
	"context"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/bans"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/gamelog"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/history"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rcon"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

// The counter of a ban (issue 20): once per visit, and only for a visit that began after the ban reached the server.

var cheater = []string{"9", "Cheater", "0", "1", "0", "0", "0", "0", "0", "5.5.5.5", "None"}

func enterCheater() gamelog.Event {
	return gamelog.Event{Kind: gamelog.KindEnter, PlayerID: "9", Name: "Cheater", Team: "GDI", IP: "5.5.5.5"}
}

// banAt makes an IP ban on the cheater that is as old as said.
func (e *env) banAt(t *testing.T, at time.Time, reach string, tags ...string) int64 {
	t.Helper()
	e.bans.Now = func() time.Time { return at }
	b, err := e.bans.Create(bans.Input{Name: "x", Identity: bans.Identity{IP: "5.5.5.5"}, MatchIP: true, Reason: "r", Reach: reach, Tags: tags})
	e.bans.Now = time.Now
	if err != nil {
		t.Fatal(err)
	}
	return b.ID
}

func (e *env) hits(id int64) int { b, _ := e.bans.Get(id); return b.Hits }

// kickAgain is the repeated kick once kickHold is over.
func (e *env) kickAgain() {
	e.in.mu.Lock()
	delete(e.in.kicked, "9")
	e.in.mu.Unlock()
	e.in.enforce("9")
}

// wantHits waits for n kicks and for the counting behind them, then compares the counter.
func (e *env) wantHits(t *testing.T, id int64, kicks, hits int) {
	t.Helper()
	eventually(t, "the kick", func() bool { return len(e.kicks()) >= kicks })
	eventually(t, "the counter", func() bool { return e.hits(id) >= hits })
	time.Sleep(200 * time.Millisecond)
	if len(e.kicks()) != kicks || e.hits(id) != hits {
		t.Fatalf("%d kicks and %d hits, want %d and %d", len(e.kicks()), e.hits(id), kicks, hits)
	}
}

// quiet is a server whose polls the test makes itself.
func quiet(t *testing.T, tags ...string) *env {
	e := setup(t, func(c *Config, d *Deps) { d.PlayerEvery, c.Tags = time.Hour, tags })
	e.settled(t)
	return e
}

// The commander starts while a banned player is on the server: the visit began when the history says, not now.
func TestStartOfTheVisitIsRestoredBeforeCounting(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		name     string
		joined   time.Duration // ago; the ban is an hour old
		hit      time.Duration // a hit recorded this long ago (0: none)
		noRow    bool
		wantHits int
	}{
		{name: "on the server before the ban", joined: 2 * time.Hour, wantHits: 0},
		{name: "came back after the ban, the kick failed so far", joined: time.Minute, wantHits: 1},
		{name: "came back after the ban and was counted already", joined: time.Minute, hit: 30 * time.Second, wantHits: 1},
		{name: "came back after an earlier hit", joined: time.Minute, hit: 10 * time.Minute, wantHits: 2},
		{name: "joined while the commander was away", noRow: true, wantHits: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := quiet(t)
			if !tc.noRow {
				e.hist.Track("s1", enterCheater(), now.Add(-tc.joined))
			}
			id := e.banAt(t, now.Add(-time.Hour), bans.ReachAll)
			if tc.hit != 0 {
				e.bans.Now = func() time.Time { return now.Add(-tc.hit) }
				e.bans.RecordHit(id)
				e.bans.Now = time.Now
			}
			e.setPlayers(cheater)
			e.in.pollPlayers(context.Background())
			e.wantHits(t, id, 1, tc.wantHits)
		})
	}
}

// The kick does not wait for the history; only the counting does, and it is right although the player has left when
// the database answers again.
func TestKickDoesNotWaitForTheStartOfTheVisit(t *testing.T) {
	old := countRetry
	countRetry = 20 * time.Millisecond
	t.Cleanup(func() { countRetry = old }) // after the instances of the subtests have stopped
	now := time.Now()
	for name, tc := range map[string]struct {
		joined time.Duration
		hits   int
	}{"before the ban": {2 * time.Hour, 0}, "after the ban": {time.Minute, 1}} {
		t.Run(name, func(t *testing.T) {
			e := quiet(t)
			e.hist.Track("s1", enterCheater(), now.Add(-tc.joined))
			id := e.banAt(t, now.Add(-time.Hour), bans.ReachAll)
			e.setPlayers(cheater)
			storetest.FailTable(t, e.st, "player_sessions")
			e.in.pollPlayers(context.Background())
			eventually(t, "the kick", func() bool { return len(e.kicks()) == 1 })
			e.srv.Emit("PLAYER", "Exit;", "GDI,9,Cheater")
			time.Sleep(100 * time.Millisecond)
			if e.hits(id) != 0 {
				t.Fatal("counted before the start of the visit was known")
			}
			storetest.Heal(e.st)
			e.wantHits(t, id, 1, tc.hits)
		})
	}
}

// The Enter line comes again during a visit: the visit was counted and stays counted.
func TestRepeatedEnterLineKeepsTheCountedMark(t *testing.T) {
	e := quiet(t)
	id := e.banAt(t, time.Now().Add(-time.Hour), bans.ReachAll)
	e.in.trackPlayer(enterCheater(), time.Now())
	e.wantHits(t, id, 1, 1)
	e.in.trackPlayer(enterCheater(), time.Now())
	e.kickAgain()
	e.wantHits(t, id, 2, 1)
	// somebody else behind the address, with the number of a player whose Exit line was missed, is a visit of her own
	other := enterCheater()
	other.Name = "Other"
	e.in.trackPlayer(other, time.Now())
	e.kickAgain()
	e.wantHits(t, id, 3, 2)
}

// The Enter line comes again while the kick is under way: the mark set after the kick is not lost with the old entry.
func TestEnterLineDuringTheKickKeepsTheCountedMark(t *testing.T) {
	e := quiet(t)
	id := e.banAt(t, time.Now().Add(-time.Hour), bans.ReachAll)
	base, reached, release := e.srv.CurrentHandler(), make(chan struct{}, 4), make(chan struct{})
	e.srv.SetHandler(func(cmd string) ([][]string, string) {
		if strings.HasPrefix(cmd, "ForceKick ") {
			reached <- struct{}{}
			<-release
		}
		return base(cmd)
	})
	e.in.trackPlayer(enterCheater(), time.Now())
	<-reached
	e.in.trackPlayer(enterCheater(), time.Now())
	close(release)
	e.wantHits(t, id, 1, 1)
	e.kickAgain()
	e.wantHits(t, id, 2, 1)
}

// The Enter line comes again for a player who was there before the ban: the visit did not begin with it.
func TestRepeatedEnterLineKeepsTheStartOfTheVisit(t *testing.T) {
	e := quiet(t)
	e.in.trackPlayer(enterCheater(), time.Now().Add(-2*time.Hour))
	id := e.banAt(t, time.Now().Add(-time.Hour), bans.ReachAll)
	e.in.trackPlayer(enterCheater(), time.Now())
	e.wantHits(t, id, 1, 0)
}

// A lost connection replaces the entries too: the visit goes on.
func TestReconnectKeepsTheCountedMark(t *testing.T) {
	e := quiet(t)
	id := e.banAt(t, time.Now().Add(-time.Hour), bans.ReachAll)
	e.setPlayers(cheater)
	e.in.pollPlayers(context.Background()) // the join was never seen: the history cannot tell
	e.wantHits(t, id, 1, 1)
	e.in.mu.Lock()
	e.in.kicked = map[string]time.Time{}
	e.in.mu.Unlock()
	e.in.onState(rcon.StateOffline, rcon.Banner{})
	e.in.onState(rcon.StateOffline, rcon.Banner{}) // and once more before a player list was seen
	e.in.onState(rcon.StateOnline, rcon.Banner{})  // wakes the poll
	e.wantHits(t, id, 2, 1)
}

// A server gets a tag: the bans on the tag reach it from then on. Who is on it already is removed and not counted.
func TestBanThatReachesTheServerLaterDoesNotCountWhoIsThere(t *testing.T) {
	e := quiet(t, "old")
	id := e.banAt(t, time.Now().Add(-time.Hour), bans.ReachTags, "eu", "us")
	e.in.trackPlayer(enterCheater(), time.Now().Add(-time.Minute))
	if len(e.kicks()) != 0 {
		t.Fatal("a ban on another tag kicked")
	}
	tag := func(tags ...string) {
		c := e.in.Config()
		c.Tags = tags
		if err := e.in.Reconfigure(c); err != nil {
			t.Fatal(err)
		}
	}
	tag("old", "eu")
	e.in.enforce("9")
	e.wantHits(t, id, 1, 0)
	time.Sleep(1100 * time.Millisecond) // times are compared in whole seconds
	e.in.trackPlayer(gamelog.Event{Kind: gamelog.KindExit, PlayerID: "9"}, time.Now())
	e.in.trackPlayer(enterCheater(), time.Now())
	e.wantHits(t, id, 2, 1)
	tag("old", "eu", "us") // the ban reached the server before the second tag
	e.in.trackPlayer(gamelog.Event{Kind: gamelog.KindExit, PlayerID: "9"}, time.Now())
	e.in.trackPlayer(enterCheater(), time.Now())
	e.wantHits(t, id, 3, 2)
}

// A ban is made to reach further by a new, wider one: it is as old as its own time.
func TestWiderBanDoesNotCountWhoIsThere(t *testing.T) {
	e := quiet(t, "eu")
	e.banAt(t, time.Now().Add(-time.Hour), bans.ReachTags, "us")
	e.in.trackPlayer(enterCheater(), time.Now().Add(-time.Minute))
	id := e.banAt(t, time.Now(), bans.ReachAll)
	e.in.enforce("9")
	e.wantHits(t, id, 1, 0)
}

// Issue 8: the connection comes back after an outage of the database, before the queue has written the join. The
// hardware id is known during the same visit once the history has it, so a ban on it holds.
func TestHardwareIDIsRestoredOnceTheQueueHasWrittenIt(t *testing.T) {
	for _, away := range []struct{ name, what string }{{"the join waits", "INSERT INTO player_sessions"}, {"the hardware id waits", "SET hwid="}} {
		t.Run(away.name, func(t *testing.T) {
			e := quiet(t)
			storetest.Fail(t, e.st, func(q string) bool { return strings.Contains(q, away.what) })
			e.in.trackPlayer(enterCheater(), time.Now())
			e.in.trackPlayer(gamelog.Event{Kind: gamelog.KindHWID, PlayerID: "9", Name: "Cheater", HWID: "HW-BAD"}, time.Now())
			e.setPlayers(cheater)
			time.Sleep(20 * time.Millisecond)
			e.in.onState(rcon.StateOffline, rcon.Banner{})
			e.in.onState(rcon.StateOnline, rcon.Banner{}) // wakes the poll
			eventually(t, "the poll", func() bool { _, ok := e.in.Player("9"); return ok })
			e.in.pollPlayers(context.Background())
			if p, _ := e.in.Player("9"); p.HWID != "" {
				t.Fatal("the hardware id cannot be known yet")
			}
			storetest.Heal(e.st)
			e.hist.Wait()
			if _, err := e.bans.Create(bans.Input{Name: "x", Identity: bans.Identity{HWID: "HW-BAD"}, Reason: "r"}); err != nil {
				t.Fatal(err)
			}
			e.in.pollPlayers(context.Background())
			eventually(t, "the hardware id", func() bool { p, _ := e.in.Player("9"); return p.HWID == "HW-BAD" })
			eventually(t, "the kick", func() bool { return len(e.kicks()) == 1 })
		})
	}
}

// Issue 8: the queue is full when the first player list after a connect arrives. The next poll closes the sessions of
// the players who are gone, with the time the connection was lost.
func TestDroppedCloseAbsentIsRepeatedByTheNextPoll(t *testing.T) {
	e := quiet(t)
	joined, lost := time.Now().Add(-2*time.Hour), time.Now().Add(-time.Hour)
	e.hist.Track("s1", gamelog.Event{Kind: gamelog.KindEnter, PlayerID: "7", Name: "Gone", IP: "7.7.7.7"}, joined)
	release := storetest.Hang(t, e.st, func(q string) bool { return strings.Contains(q, "INSERT INTO player_sessions") })
	for k := 0; k < 5000; k++ { // more than the queue holds
		e.hist.TrackAsync("other", gamelog.Event{Kind: gamelog.KindHWID, PlayerID: "1"}, time.Now())
		if k == 0 {
			e.hist.TrackAsync("other", gamelog.Event{Kind: gamelog.KindEnter, PlayerID: "1"}, time.Now())
		}
	}
	e.in.mu.Lock()
	e.in.syncSessions, e.in.lostAt = true, lost // as after a reconnect
	e.in.mu.Unlock()
	e.in.pollPlayers(context.Background())
	release()
	e.hist.Wait()
	e.in.pollPlayers(context.Background())
	e.hist.Wait()
	s, _ := e.hist.Latest("s1", "7")
	if s.LeftAt == nil || store.Time(*s.LeftAt) != store.Time(lost) {
		t.Fatalf("the session ended %v, want %v", s.LeftAt, lost)
	}
}

// A poll does not wait for the second read of identifiers the queue had not written yet, neither while events wait nor
// when they are written: with a history that hangs it still enforces a ban made meanwhile.
func TestPollDoesNotWaitForTheSecondReadOfTheHistory(t *testing.T) {
	for _, written := range []bool{false, true} {
		t.Run(map[bool]string{false: "an event waits", true: "all is written"}[written], func(t *testing.T) {
			e := quiet(t)
			storetest.Fail(t, e.st, func(q string) bool { return strings.Contains(q, "SET hwid=") })
			e.hist.TrackAsync("s1", enterCheater(), time.Now())
			e.hist.TrackAsync("s1", gamelog.Event{Kind: gamelog.KindHWID, PlayerID: "9", Name: "Cheater", HWID: "HW"}, time.Now())
			eventually(t, "the join in the history", func() bool { _, ok := e.hist.Latest("s1", "9"); return ok })
			e.setPlayers(cheater)
			e.in.pollPlayers(context.Background()) // reads the join, the hardware id still waits
			e.identitiesRead(t)
			if written {
				storetest.Heal(e.st)
				e.hist.Wait()
			}
			e.banAt(t, time.Now(), bans.ReachAll)
			storetest.Hang(t, e.st, func(q string) bool { return strings.HasPrefix(q, "SELECT") && strings.Contains(q, "player_sessions") })
			for k := 1; k <= 2; k++ {
				start := time.Now()
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				e.in.pollPlayers(ctx)
				cancel()
				if d := time.Since(start); d > time.Second {
					t.Fatalf("poll %d took %v", k, d)
				}
			}
			eventually(t, "the kick", func() bool { return len(e.kicks()) == 1 })
		})
	}
}

// The connection was away and the number belongs to somebody else with the same name, told by the hardware id: her
// visit is her own, and her own ban counts it.
func TestReusedNumberAndNameIsAVisitOfItsOwn(t *testing.T) {
	e := quiet(t)
	ban := func(hwid string) int64 {
		e.bans.Now = func() time.Time { return time.Now().Add(-time.Hour) }
		defer func() { e.bans.Now = time.Now }()
		b, err := e.bans.Create(bans.Input{Name: "x", Identity: bans.Identity{HWID: hwid}, Reason: "r"})
		if err != nil {
			t.Fatal(err)
		}
		return b.ID
	}
	a, b := ban("HW-A"), ban("HW-B")
	line := func(hwid string) gamelog.Event {
		return gamelog.Event{Kind: gamelog.KindHWID, PlayerID: "9", Name: "Player", HWID: hwid}
	}
	e.in.trackPlayer(line("HW-A"), time.Now())
	e.wantHits(t, a, 1, 1)
	e.in.mu.Lock()
	e.in.before, e.in.idents, e.in.kicked = e.in.idents, map[string]*ident{}, map[string]time.Time{} // as after a loss
	e.in.mu.Unlock()
	e.in.trackPlayer(line("HW-B"), time.Now())
	e.wantHits(t, b, 2, 1)
}

// identitiesRead waits until no lookup of identifiers is under way (restoreIdentities).
func (e *env) identitiesRead(t *testing.T) {
	t.Helper()
	eventually(t, "the lookup of the identifiers", func() bool { e.in.mu.Lock(); defer e.in.mu.Unlock(); return !e.in.reading })
}

func isLookup(q string) bool {
	return strings.HasPrefix(q, "SELECT") && strings.Contains(q, "ORDER BY id DESC LIMIT 1") && !strings.Contains(q, "joined_at<=")
}

func (e *env) banHWID(t *testing.T, hwid string) int64 {
	t.Helper()
	e.bans.Now = func() time.Time { return time.Now().Add(-time.Hour) }
	defer func() { e.bans.Now = time.Now }()
	b, err := e.bans.Create(bans.Input{Name: "x", Identity: bans.Identity{HWID: hwid}, Reason: "r"})
	if err != nil {
		t.Fatal(err)
	}
	return b.ID
}

// The first lookup of identifiers does not hold up a poll either, and who it finds banned is kicked at once, although
// the lookup of the next player hangs.
func TestPollDoesNotWaitForTheFirstReadOfTheHistory(t *testing.T) {
	e := quiet(t)
	second := append([]string{}, cheater...)
	second[0] = "10"
	for _, pid := range []string{"9", "10"} {
		ev := enterCheater()
		ev.PlayerID, ev.HWID = pid, "HW-"+pid
		e.hist.Track("s1", ev, time.Now())
		e.banHWID(t, "HW-"+pid)
	}
	e.setPlayers(cheater, second)
	var n atomic.Int32
	storetest.Hang(t, e.st, func(q string) bool { return isLookup(q) && n.Add(1) > 1 })
	for k := 1; k <= 2; k++ {
		start := time.Now()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		e.in.pollPlayers(ctx)
		cancel()
		if d := time.Since(start); d > time.Second {
			t.Fatalf("poll %d took %v", k, d)
		}
	}
	eventually(t, "the kick of the first player", func() bool { return len(e.kicks()) == 1 })
}

// The player changes her name around the lookup: the identifiers are still hers and are not lost for the stay.
func TestRenameDuringTheLookupKeepsTheIdentifiers(t *testing.T) {
	for _, before := range []bool{true, false} {
		t.Run(map[bool]string{true: "history has the new name", false: "history had the old name"}[before], func(t *testing.T) {
			e := quiet(t)
			ev := enterCheater()
			ev.HWID = "HW"
			e.hist.Track("s1", ev, time.Now())
			e.setPlayers(cheater)
			rename := func() {
				e.in.trackPlayer(gamelog.Event{Kind: gamelog.KindChangeName, PlayerID: "9", Name: "Renamed"}, time.Now())
				e.hist.Wait()
			}
			if before { // between the poll and its lookup
				e.in.mu.Lock()
				e.in.reading = true // no lookup yet
				e.in.mu.Unlock()
				e.in.pollPlayers(context.Background())
				e.in.mu.Lock()
				todo := map[string]*ident{"9": e.in.idents["9"]}
				e.in.mu.Unlock()
				rename()
				e.in.readIdentities(context.Background(), "s1", todo)
				e.in.mu.Lock()
				e.in.reading = false
				e.in.mu.Unlock()
			} else { // between the answer of the history and its use
				hit, release := storetest.PauseAfter(t, isLookup)
				e.in.pollPlayers(context.Background())
				<-hit
				rename()
				release()
				e.identitiesRead(t)
				e.setPlayers(append([]string{"9", "Renamed"}, cheater[2:]...))
				e.in.pollPlayers(context.Background())
			}
			eventually(t, "the hardware id", func() bool { p, _ := e.in.Player("9"); return p.HWID == "HW" })
		})
	}
}

// A poll takes the new player for the one of before the outage, by name and address; the hardware id line says that
// she is somebody else.
func TestOtherHardwareIDEndsAVisitThatWasTakenOver(t *testing.T) {
	e := quiet(t)
	a, b := e.banHWID(t, "HW-A"), e.banHWID(t, "HW-B")
	line := func(hwid string) gamelog.Event {
		return gamelog.Event{Kind: gamelog.KindHWID, PlayerID: "9", Name: "Cheater", HWID: hwid}
	}
	e.in.trackPlayer(line("HW-A"), time.Now())
	e.wantHits(t, a, 1, 1)
	e.in.mu.Lock()
	e.in.before, e.in.idents, e.in.kicked = e.in.idents, map[string]*ident{}, map[string]time.Time{} // as after a loss
	e.in.mu.Unlock()
	e.setPlayers(cheater)
	e.in.pollPlayers(context.Background())
	e.identitiesRead(t)
	e.in.mu.Lock()
	e.in.kicked = map[string]time.Time{}
	e.in.mu.Unlock()
	kicks := len(e.kicks())
	e.in.trackPlayer(line("HW-B"), time.Now())
	e.wantHits(t, b, kicks+1, 1)
	if e.hits(a) != 1 {
		t.Errorf("%d hits of the other ban", e.hits(a))
	}
}

// The lookup fills the list that the polls work with (for the race detector: here it fills it all the time).
func TestLookupAndPollsShareTheList(t *testing.T) {
	e := quiet(t)
	list := [][]string{}
	for k := 0; k < 60; k++ {
		list = append(list, append([]string{strconv.Itoa(100 + k), "Cheater"}, cheater[2:]...))
	}
	e.setPlayers(list...)
	e.in.pollPlayers(context.Background())
	e.identitiesRead(t)
	found := history.Session{Name: "Cheater", IP: "5.5.5.5", HWID: "HW", JoinedAt: time.Now()}
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for k := 0; ; k++ {
			select {
			case <-stop:
				return
			default:
			}
			pid := strconv.Itoa(100 + k%60)
			e.in.mu.Lock()
			d := e.in.idents[pid]
			d.restore = true
			e.in.mu.Unlock()
			if !e.in.fillIdentity(pid, d, found, true, true) && k < 60 {
				t.Errorf("player %s was not filled", pid)
			}
		}
	}()
	for end := time.Now().Add(time.Second); time.Now().Before(end); {
		e.in.pollPlayers(context.Background())
	}
	close(stop)
	<-done
}

// lose is the state after a lost connection: the entries are kept aside until the next player list.
func (e *env) lose() {
	e.in.mu.Lock()
	defer e.in.mu.Unlock()
	e.in.before, e.in.idents, e.in.kicked = e.in.idents, map[string]*ident{}, map[string]time.Time{}
}

func hwidLine(hwid string) gamelog.Event {
	return gamelog.Event{Kind: gamelog.KindHWID, PlayerID: "9", Name: "Cheater", HWID: hwid}
}

// The identifiers in the history are those of a player before; the log says that somebody else with the name, number
// and address is on. She gets none of them and is not kicked for the other one's ban, in whatever order it happens.
func TestIdentifiersOfAnotherPersonAreNotLent(t *testing.T) {
	for _, tc := range []struct {
		name          string
		known, during bool // the visit was taken over from an entry with HW-A; the line comes during the lookup
	}{{"taken over, line after the lookup", true, false}, {"taken over, line during the lookup", true, true}, {"line during the first lookup", false, true}} {
		t.Run(tc.name, func(t *testing.T) {
			e := quiet(t)
			ev := enterCheater()
			ev.HWID, ev.SteamID, ev.UUID = "HW-A", "ST-A", "UU-A"
			e.hist.Track("s1", ev, time.Now())
			if tc.known {
				e.in.trackPlayer(hwidLine("HW-A"), time.Now())
				e.hist.Wait()
				e.lose()
			}
			e.setPlayers(cheater)
			hit, release := storetest.PauseAfter(t, isLookup)
			e.in.pollPlayers(context.Background())
			<-hit
			if !tc.during {
				release()
				e.identitiesRead(t)
			}
			if _, err := e.bans.Create(bans.Input{Name: "a", Identity: bans.Identity{SteamID: "ST-A"}, Reason: "r"}); err != nil {
				t.Fatal(err)
			}
			e.in.trackPlayer(hwidLine("HW-B"), time.Now())
			release()
			e.identitiesRead(t)
			e.in.enforce("9")
			time.Sleep(100 * time.Millisecond)
			e.in.mu.Lock()
			d := *e.in.idents["9"]
			e.in.mu.Unlock()
			if d.hwid != "HW-B" || d.steam != "" || d.uuid != "" || len(e.kicks()) != 0 {
				t.Errorf("hwid %q steam %q uuid %q, kicks %v", d.hwid, d.steam, d.uuid, e.kicks())
			}
		})
	}
}

// Between the entry with the known hardware id and the line with another one there is an entry that never got one.
func TestTakenOverVisitRemembersWhoHadItAcrossAnEmptyEntry(t *testing.T) {
	e := quiet(t)
	a, b := e.banHWID(t, "HW-A"), e.banHWID(t, "HW-B")
	e.in.trackPlayer(hwidLine("HW-A"), time.Now())
	e.wantHits(t, a, 1, 1)
	e.lose()
	e.setPlayers(cheater)
	storetest.Hang(t, e.st, isLookup) // the identifiers are still being read
	e.in.pollPlayers(context.Background())
	e.in.trackPlayer(enterCheater(), time.Now())
	e.in.trackPlayer(hwidLine("HW-B"), time.Now())
	e.wantHits(t, b, 2, 1)
}

// The connection flickers while a lookup runs: its answer is for an entry that is gone, and the new one is looked up
// right after, not at the next poll (here: in an hour).
func TestLookupFollowsForWhoCameDuringOne(t *testing.T) {
	e := quiet(t)
	ev := enterCheater()
	ev.HWID = "HW"
	e.hist.Track("s1", ev, time.Now())
	e.setPlayers(cheater)
	hit, release := storetest.PauseAfter(t, isLookup)
	e.in.pollPlayers(context.Background())
	<-hit
	entry := func() *ident { e.in.mu.Lock(); defer e.in.mu.Unlock(); return e.in.idents["9"] }
	old := entry()
	e.in.onState(rcon.StateOffline, rcon.Banner{})
	e.in.onState(rcon.StateOnline, rcon.Banner{}) // wakes the poll
	eventually(t, "the poll after the reconnect", func() bool {
		d := entry()
		e.in.mu.Lock()
		defer e.in.mu.Unlock()
		return d != nil && d != old && !e.in.syncSessions
	})
	time.Sleep(100 * time.Millisecond) // that poll is over
	release()
	eventually(t, "the hardware id", func() bool { p, _ := e.in.Player("9"); return p.HWID == "HW" })
}

// A lookup that failed is not repeated before the next poll.
func TestFailedLookupWaitsForTheNextPoll(t *testing.T) {
	e := quiet(t)
	e.setPlayers(cheater)
	var n atomic.Int32
	storetest.Fail(t, e.st, func(q string) bool { return isLookup(q) && n.Add(1) > 0 })
	e.in.pollPlayers(context.Background())
	time.Sleep(300 * time.Millisecond)
	if n.Load() != 1 {
		t.Errorf("%d lookups after one poll", n.Load())
	}
}

// The log named only the SteamID of who is there now; the session in the history then shows that she is not the one the
// visit was taken over from. Her own ban does not wait because the other one was kicked just before.
func TestHistoryShowsThatATakenOverVisitIsSomebodyElses(t *testing.T) {
	e := quiet(t)
	e.in.trackPlayer(hwidLine("HW-A"), time.Now())
	e.hist.Wait()
	e.lose()
	e.setPlayers(cheater)
	hit, release := storetest.PauseAfter(t, isLookup)
	e.in.pollPlayers(context.Background())
	<-hit
	e.in.mu.Lock()
	asked := e.in.idents["9"]
	e.in.mu.Unlock()
	ev := hwidLine("")
	ev.SteamID = "ST-B"
	e.in.trackPlayer(ev, time.Now())
	e.in.mu.Lock()
	e.in.kicked["9"] = time.Now()
	e.in.mu.Unlock()
	hers := history.Session{Name: "Cheater", IP: "5.5.5.5", HWID: "HW-B", SteamID: "ST-B", JoinedAt: time.Now()}
	if !e.in.fillIdentity("9", asked, hers, true, true) {
		t.Fatal("her session was not taken")
	}
	e.in.mu.Lock()
	d := *e.in.idents["9"]
	_, held := e.in.kicked["9"]
	e.in.mu.Unlock()
	release()
	if d.hwid != "HW-B" || d.steam != "ST-B" || d.taken != nil || held {
		t.Errorf("hwid %q steam %q, still taken over: %v, kick held: %v", d.hwid, d.steam, d.taken != nil, held)
	}
}
