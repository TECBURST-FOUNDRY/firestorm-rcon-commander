// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package instance

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/bans"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/gamelog"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/history"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

// Issue 32: after a restart of the commander the identifiers of who is on the server come from the open visits in the
// history, found by number, name and address. That can be somebody else, who came while the commander was away.

// restartAll is a restart of the commander: a new history and a new instance on the same database. The game gives no
// player list until firstList.
func (e *env) restartAll(t *testing.T) {
	t.Helper()
	base := e.srv.CurrentHandler()
	e.srv.SetHandler(func(cmd string) ([][]string, string) {
		if strings.HasPrefix(cmd, "ClientVarList") && e.noList.Load() {
			return nil, ""
		}
		return base(cmd)
	})
	e.noList.Store(true)
	e.deps.PlayerEvery = time.Hour
	e.restart(t, func() {
		e.hist.Close()
		hs, err := history.New(e.st)
		if err != nil {
			t.Fatal(err)
		}
		e.hist, e.deps.History = hs, hs
	})
	eventually(t, "online again", func() bool { return e.in.Summary().State == "online" })
}

// firstList puts the cheater on the list and waits until it was seen and the history was read.
func (e *env) firstList(t *testing.T) {
	t.Helper()
	e.noList.Store(false)
	e.setPlayers(cheater)
	e.in.pollPlayers(context.Background())
	e.identitiesRead(t)
	e.hist.Wait()
}

// afterRestart is a server where a player with the identifiers of ev was on when the commander stopped.
func afterRestart(t *testing.T, ids history.IDs) *env {
	t.Helper()
	e := quiet(t)
	ev := enterCheater()
	ev.HWID, ev.UUID, ev.SteamID = ids.HWID, ids.UUID, ids.SteamID
	e.hist.Track("s1", ev, time.Now().Add(-2*time.Hour))
	e.restartAll(t)
	return e
}

var idsA = history.IDs{HWID: "HW-A", UUID: "UU-A", SteamID: "0xA"}

func line(ids history.IDs) gamelog.Event {
	return gamelog.Event{Kind: gamelog.KindHWID, PlayerID: "9", Name: "Cheater", Team: "GDI", HWID: ids.HWID, UUID: ids.UUID, SteamID: ids.SteamID}
}

func (e *env) ban(t *testing.T, i bans.Identity) int64 {
	t.Helper()
	e.bans.Now = func() time.Time { return time.Now().Add(-time.Hour) }
	defer func() { e.bans.Now = time.Now }()
	b, err := e.bans.Create(bans.Input{Name: "x", Identity: i, Reason: "r"})
	if err != nil {
		t.Fatal(err)
	}
	return b.ID
}

func (e *env) ids(t *testing.T) history.IDs {
	t.Helper()
	p, ok := e.in.Player("9")
	if !ok {
		t.Fatal("the player is not on the list")
	}
	return history.IDs{HWID: p.HWID, UUID: p.UUID, SteamID: p.SteamID}
}

// rows are the visits of the number, oldest first.
func (e *env) rows(t *testing.T) []history.Session {
	t.Helper()
	e.hist.Wait()
	all, _, err := e.hist.SearchAll("", 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	slices.SortFunc(all, func(a, b history.Session) int { return int(a.ID - b.ID) })
	return all
}

func TestRestartDoesNotKickForTheBanOfWhoWasThereBefore(t *testing.T) {
	e := afterRestart(t, idsA)
	e.firstList(t)
	if got := e.ids(t); got != idsA {
		t.Fatalf("the identifiers of the history: %+v", got)
	}
	id := e.ban(t, bans.Identity{SteamID: "0xA"})
	e.in.trackPlayer(line(history.IDs{HWID: "HW-B", UUID: "UU-B"}), time.Now())
	if got := e.ids(t); got != (history.IDs{HWID: "HW-B", UUID: "UU-B"}) {
		t.Errorf("the player list has %+v", got)
	}
	e.in.pollPlayers(context.Background())
	time.Sleep(100 * time.Millisecond)
	if len(e.kicks()) != 0 || e.hits(id) != 0 {
		t.Errorf("kicked by the ban of somebody else: %v, %d hits", e.kicks(), e.hits(id))
	}
}

var idsB = history.IDs{HWID: "HW-B", UUID: "UU-B"}

// What the log says after the restart, in every order with the reading of the history: a player who is somebody else has
// nothing of the one before, in memory, on the list and in the history, also after one more restart; the same person
// goes on with one visit and all her identifiers.
func TestRestartTellsWhoIsThere(t *testing.T) {
	enter := func(ids history.IDs) gamelog.Event {
		ev := enterCheater()
		ev.HWID, ev.UUID, ev.SteamID = ids.HWID, ids.UUID, ids.SteamID
		return ev
	}
	hw := func(v string) gamelog.Event { return line(history.IDs{HWID: v}) }
	uu := func(v string) gamelog.Event { return line(history.IDs{UUID: v}) }
	exit := gamelog.Event{Kind: gamelog.KindExit, PlayerID: "9", Name: "Cheater"}
	for _, tc := range []struct {
		name string
		had  history.IDs
		log  []gamelog.Event
		want history.IDs // of the player at the end
		rows int
	}{
		{name: "same hardware id", had: idsA, log: []gamelog.Event{hw("hw-a")}, want: history.IDs{HWID: "hw-a", UUID: "UU-A", SteamID: "0xA"}, rows: 1},
		{name: "same UUID", had: idsA, log: []gamelog.Event{uu("UU-A")}, want: idsA, rows: 1},
		{name: "a line without identifiers", had: idsA, log: []gamelog.Event{hw("")}, want: idsA, rows: 1},
		{name: "no line", had: idsA, want: idsA, rows: 1},
		{name: "other hardware id", had: idsA, log: []gamelog.Event{hw("HW-B")}, want: history.IDs{HWID: "HW-B"}, rows: 2},
		{name: "other UUID", had: idsA, log: []gamelog.Event{uu("UU-B")}, want: history.IDs{UUID: "UU-B"}, rows: 2},
		{name: "same hardware id, other UUID", had: idsA, log: []gamelog.Event{line(history.IDs{HWID: "HW-A", UUID: "UU-B"})}, want: history.IDs{HWID: "HW-A", UUID: "UU-B"}, rows: 2},
		{name: "an empty line, then another hardware id", had: idsA, log: []gamelog.Event{hw(""), hw("HW-B")}, want: history.IDs{HWID: "HW-B"}, rows: 2},
		{name: "only the hardware id was known", had: history.IDs{HWID: "HW-A"}, log: []gamelog.Event{uu("UU-B"), hw("HW-B")}, want: idsB, rows: 2},
		{name: "nothing in common", had: history.IDs{SteamID: "0xA"}, log: []gamelog.Event{hw("HW-A")}, want: history.IDs{HWID: "HW-A", SteamID: "0xA"}, rows: 1},
		{name: "nothing was known", log: []gamelog.Event{line(idsB)}, want: idsB, rows: 1},
		{name: "joins again without Steam", had: idsA, log: []gamelog.Event{enter(history.IDs{}), line(idsB)}, want: idsB, rows: 2},
		{name: "joins again with her SteamID, then another hardware id", had: history.IDs{HWID: "HW-A"}, log: []gamelog.Event{enter(history.IDs{SteamID: "0xB"}), hw("HW-B")}, want: history.IDs{HWID: "HW-B", SteamID: "0xB"}, rows: 2},
		{name: "joins with another SteamID", had: idsA, log: []gamelog.Event{enter(history.IDs{SteamID: "0xB"})}, want: history.IDs{SteamID: "0xB"}, rows: 2},
		{name: "leaves, the number is used again", had: idsA, log: []gamelog.Event{exit, enter(history.IDs{}), hw("HW-B")}, want: history.IDs{HWID: "HW-B"}, rows: 2},
	} {
		for _, when := range []string{"before the list", "during the lookup", "after the lookup", "after the lookup, the database is away"} {
			t.Run(tc.name+"/"+when, func(t *testing.T) {
				e := afterRestart(t, tc.had)
				say := func() {
					for _, ev := range tc.log {
						e.in.trackPlayer(ev, time.Now())
					}
				}
				switch when {
				case "before the list":
					say()
					e.firstList(t)
				case "during the lookup":
					hit, release := storetest.PauseAfter(t, isLookup)
					e.noList.Store(false)
					e.setPlayers(cheater)
					e.in.pollPlayers(context.Background())
					select {
					case <-hit:
						say()
					case <-time.After(3 * time.Second):
						t.Error("no lookup")
					}
					release()
					e.identitiesRead(t)
				case "after the lookup":
					e.firstList(t)
					say()
				default:
					e.firstList(t)
					storetest.FailTable(t, e.st, "player_sessions")
					say()
					e.in.pollPlayers(context.Background())
					e.identitiesRead(t)
					storetest.Heal(e.st)
				}
				e.hist.Wait()
				e.in.pollPlayers(context.Background()) // reads what had to wait
				e.identitiesRead(t)
				if got := e.ids(t); got != tc.want {
					t.Errorf("the list has %+v, want %+v", got, tc.want)
				}
				rows := e.rows(t)
				if len(rows) != tc.rows {
					t.Fatalf("%d visits, want %d: %+v", len(rows), tc.rows, rows)
				}
				if first := rows[0].IDs(); tc.rows > 1 && (first != tc.had || rows[0].LeftAt == nil) {
					t.Errorf("the visit of before: %+v, left %v", first, rows[0].LeftAt)
				}
				if last := rows[len(rows)-1]; last.LeftAt != nil || last.IDs().Contradicts(tc.want) || tc.rows > 1 && (last.IDs() != tc.want || last.Name != "Cheater" || last.IP != "5.5.5.5") {
					t.Errorf("her visit: %+v", last)
				}
				e.restartAll(t) // what is in the history now is hers
				e.firstList(t)
				if got := e.ids(t); got.Contradicts(tc.want) || tc.rows > 1 && got != tc.want {
					t.Errorf("after one more restart: %+v, want %+v", got, tc.want)
				}
			})
		}
	}
}

// Her own bans hold, and count her own visit; the ban of the one before does neither.
func TestRestartBansHoldForTheRightPerson(t *testing.T) {
	for _, before := range []bool{true, false} {
		t.Run(map[bool]string{true: "line before the list", false: "line after the lookup"}[before], func(t *testing.T) {
			e := afterRestart(t, idsA)
			b := e.ban(t, bans.Identity{HWID: "HW-B"})
			var a int64
			if before { // the ban is there first: nothing may be lent at all
				a = e.ban(t, bans.Identity{SteamID: "0xA"})
				e.in.trackPlayer(line(idsB), time.Now())
				e.firstList(t)
			} else {
				e.firstList(t)
				a = e.ban(t, bans.Identity{SteamID: "0xA"})
				e.in.trackPlayer(line(idsB), time.Now())
			}
			e.wantHits(t, b, 1, 1)
			e.kickAgain()
			e.wantHits(t, b, 2, 1)
			if e.hits(a) != 0 {
				t.Errorf("%d hits of the ban of somebody else", e.hits(a))
			}
		})
	}
}

// The same person was banned while the commander could not know her SteamID from the log: it is read from the history
// although her hardware id line came first, and the visit began when the history says.
func TestRestartReadsTheSteamIDAfterAHardwareIDLine(t *testing.T) {
	e := afterRestart(t, idsA)
	id := e.ban(t, bans.Identity{SteamID: "0xA"}) // an hour ago; she came two hours ago
	e.in.trackPlayer(line(history.IDs{HWID: "HW-A"}), time.Now())
	e.firstList(t)
	e.wantHits(t, id, 1, 0)
}

// A kick for the ban of the one before is under way when the log says who it is: it is no return of the banned person,
// and it does not hold up a ban of her own.
func TestRestartKickUnderWayIsNotCounted(t *testing.T) {
	e := afterRestart(t, idsA)
	e.bans.Now = func() time.Time { return time.Now().Add(-3 * time.Hour) }
	a, err := e.bans.Create(bans.Input{Name: "x", Identity: bans.Identity{SteamID: "0xA"}, Reason: "r"}) // before A came
	e.bans.Now = time.Now
	if err != nil {
		t.Fatal(err)
	}
	b := e.ban(t, bans.Identity{HWID: "HW-B"})
	base, reached, release := e.srv.CurrentHandler(), make(chan struct{}, 4), make(chan struct{})
	e.srv.SetHandler(func(cmd string) ([][]string, string) {
		if strings.HasPrefix(cmd, "ForceKick ") {
			reached <- struct{}{}
			<-release
		}
		return base(cmd)
	})
	e.firstList(t)
	<-reached
	e.in.trackPlayer(line(idsB), time.Now())
	close(release)
	e.wantHits(t, b, 2, 1)
	if e.hits(a.ID) != 0 {
		t.Errorf("%d hits of the ban of somebody else", e.hits(a.ID))
	}
}

// A dialog that was opened for the one before does not ban the player who is there.
func TestRestartDialogOfTheOneBeforeIsRefused(t *testing.T) {
	e := afterRestart(t, idsA)
	e.firstList(t)
	p, _ := e.in.Player("9")
	check := PlayerCheck{Name: p.Name, JoinedAt: p.JoinedAt}
	if !e.in.CheckPlayer("9", check) {
		t.Fatal("the player on the list is not accepted")
	}
	e.in.trackPlayer(line(idsB), time.Now())
	if e.in.CheckPlayer("9", check) {
		t.Error("the player is taken for the one before")
	}
}
