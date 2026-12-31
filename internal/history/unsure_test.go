// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package history

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/gamelog"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

// A session that went on after a restart by name and address ends when the log gives other identifiers, at the time of
// the player list; the answer of the database may get lost meanwhile. Within a visit the log was read of without a
// break, another hardware id is no other person.
func TestOtherIdentifiersEndAnUnsureSession(t *testing.T) {
	for _, tc := range []struct {
		name string
		mod  func(st *store.Store)
	}{
		{"plain", nil},
		{"the answer is lost", func(st *store.Store) {
			storetest.FailCommit(t, st)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st, err := storetest.Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			r, _ := New(st)
			now := time.Now().Truncate(time.Second)
			hw := func(id string) gamelog.Event { return gamelog.Event{Kind: gamelog.KindHWID, PlayerID: "9", HWID: id} }
			r.Track("s1", gamelog.Event{Kind: gamelog.KindEnter, PlayerID: "9", Name: "Alice", IP: "1.1.1.1", SteamID: "0xA"}, now.Add(-time.Hour))
			r.Track("s1", hw("HW-0"), now.Add(-time.Hour))
			r.Track("s1", hw("HW-A"), now.Add(-time.Hour)) // no break: the same visit
			if s, _ := r.Latest("s1", "9"); s.HWID != "HW-A" || s.SteamID != "0xA" || s.LeftAt != nil {
				t.Fatalf("one visit: %+v", s)
			}
			r.Close()
			if r, err = New(st); err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			listed := now.Add(-time.Minute)
			r.CloseAbsent("s1", map[string]Who{"9": {Name: "Alice", IP: "1.1.1.1"}}, listed, time.Time{})
			r.Wait()
			if tc.mod != nil {
				tc.mod(st)
			}
			r.TrackAsync("s1", hw("HW-B"), now)
			r.Wait()
			all, _, err := r.SearchAll("", 10, 0)
			if err != nil || len(all) != 2 {
				t.Fatalf("%v, %d rows: %+v", err, len(all), all)
			}
			for _, s := range all {
				switch {
				case s.SteamID == "0xA":
					if s.HWID != "HW-A" || s.LeftAt == nil || !s.LeftAt.Equal(listed) {
						t.Errorf("the session of before: %+v", s)
					}
				case s.HWID != "HW-B" || s.LeftAt != nil || !strings.EqualFold(s.Name, "Alice") || !s.JoinedAt.Equal(now):
					t.Errorf("her session: %+v", s)
				}
			}
		})
	}
}

// She changed her name before the log gave her identifiers: the session of before gets its name back, hers has the new
// one, also when the answer of the database is lost on the way.
func TestNameChangeInAnUnsureSessionIsGivenBack(t *testing.T) {
	for _, lost := range []bool{false, true} {
		t.Run(map[bool]string{false: "plain", true: "the answer is lost"}[lost], func(t *testing.T) {
			st, err := storetest.Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			r, _ := New(st)
			now := time.Now().Truncate(time.Second)
			ev := gamelog.Event{Kind: gamelog.KindEnter, PlayerID: "9", Name: "Alice", IP: "1.1.1.1", HWID: "HW-A"}
			r.Track("s1", ev, now.Add(-time.Hour))
			r.Close()
			if r, err = New(st); err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			r.CloseAbsent("s1", map[string]Who{"9": {Name: "Alice", IP: "1.1.1.1"}}, now, time.Time{})
			r.Wait()
			for _, name := range []string{"Bea", "Beatrice"} {
				r.TrackAsync("s1", gamelog.Event{Kind: gamelog.KindChangeName, PlayerID: "9", Name: name}, now)
			}
			r.Wait()
			if lost {
				storetest.FailCommit(t, st)
			}
			r.TrackAsync("s1", gamelog.Event{Kind: gamelog.KindHWID, PlayerID: "9", HWID: "HW-B", UUID: "UU-B"}, now)
			r.Wait()
			all, _, err := r.SearchAll("", 10, 0)
			if err != nil || len(all) != 2 {
				t.Fatalf("%v, %d rows: %+v", err, len(all), all)
			}
			for _, s := range all {
				if s.LeftAt != nil && (s.Name != "Alice" || s.IDs() != IDs{HWID: "HW-A"}) || s.LeftAt == nil && (s.Name != "Beatrice" || s.IDs() != IDs{HWID: "HW-B", UUID: "UU-B"}) {
					t.Errorf("%+v", s)
				}
			}
		})
	}
}

// Two times without the log. What a session got in the first one, a name or identifiers, is its own at the second: the
// player who has the number then takes nothing out of it and adds nothing to it.
func TestSessionKeepsItsDataWhenTheNumberIsUsedAgain(t *testing.T) {
	a, b := IDs{HWID: "HW-A", UUID: "UU-A"}, IDs{HWID: "HW-B", UUID: "UU-B"}
	all := IDs{HWID: "HW-A", UUID: "UU-A", SteamID: "0xA"}
	steam := IDs{SteamID: "0xA"}
	type row struct {
		name string
		ids  IDs
	}
	for _, tc := range []struct {
		name string
		do   func(r *Recorder, say func(kind gamelog.Kind, name string, ids IDs), gap func(who Who))
		want []row // oldest first
	}{
		{"new name, then somebody else", func(r *Recorder, say func(gamelog.Kind, string, IDs), gap func(Who)) {
			say(gamelog.KindEnter, "Alice", all)
			gap(Who{Name: "Alice", IP: "1.1.1.1"})
			say(gamelog.KindChangeName, "Alicia", IDs{})
			gap(Who{Name: "Bob", IP: "2.2.2.2"})
		}, []row{{"Alicia", all}, {"Bob", IDs{}}}},
		{"new name, then somebody else with it", func(r *Recorder, say func(gamelog.Kind, string, IDs), gap func(Who)) {
			say(gamelog.KindEnter, "Alice", all)
			gap(Who{Name: "Alice", IP: "1.1.1.1"})
			say(gamelog.KindChangeName, "Alicia", IDs{})
			gap(Who{Name: "Alicia", IP: "1.1.1.1"})
			say(gamelog.KindHWID, "Alicia", b)
		}, []row{{"Alicia", all}, {"Alicia", b}}},
		{"joins before the first list, the hardware id comes after it", func(r *Recorder, say func(gamelog.Kind, string, IDs), gap func(Who)) {
			r.Fence("s1", time.Now().Add(-time.Hour))
			say(gamelog.KindEnter, "Alice", steam)
			r.CloseAbsent("s1", map[string]Who{"9": {Name: "Alice", IP: "1.1.1.1"}}, time.Now(), time.Time{})
			say(gamelog.KindHWID, "Alice", a)
			gap(Who{Name: "Bob", IP: "2.2.2.2"})
		}, []row{{"Alice", all}, {"Bob", IDs{}}}},
		{"the same, then somebody else with the name and address", func(r *Recorder, say func(gamelog.Kind, string, IDs), gap func(Who)) {
			r.Fence("s1", time.Now().Add(-time.Hour))
			say(gamelog.KindEnter, "Alice", steam)
			r.CloseAbsent("s1", map[string]Who{"9": {Name: "Alice", IP: "1.1.1.1"}}, time.Now(), time.Time{})
			say(gamelog.KindHWID, "Alice", a)
			gap(Who{Name: "Alice", IP: "1.1.1.1"})
			say(gamelog.KindHWID, "Alice", b)
		}, []row{{"Alice", all}, {"Alice", b}}},
		{"no identifiers yet, the hardware id comes after the gap", func(r *Recorder, say func(gamelog.Kind, string, IDs), gap func(Who)) {
			say(gamelog.KindEnter, "Alice", IDs{})
			gap(Who{Name: "Alice", IP: "1.1.1.1"})
			say(gamelog.KindHWID, "Alice", a)
			gap(Who{Name: "Bob", IP: "2.2.2.2"})
		}, []row{{"Alice", a}, {"Bob", IDs{}}}},
		{"nothing in common: a session of its own, the one of before stays as it is", func(r *Recorder, say func(gamelog.Kind, string, IDs), gap func(Who)) {
			say(gamelog.KindEnter, "Alice", steam)
			gap(Who{Name: "Alice", IP: "1.1.1.1"})
			say(gamelog.KindHWID, "Alice", b)
			say(gamelog.KindEnter, "Alice", IDs{SteamID: "0xB"})
		}, []row{{"Alice", steam}, {"Alice", b}, {"Alice", IDs{SteamID: "0xB"}}}},
		{"new name, then nothing in common: no proof, the name stays", func(r *Recorder, say func(gamelog.Kind, string, IDs), gap func(Who)) {
			say(gamelog.KindEnter, "Alice", steam)
			gap(Who{Name: "Alice", IP: "1.1.1.1"})
			say(gamelog.KindChangeName, "Alicia", IDs{})
			say(gamelog.KindHWID, "Alicia", b)
		}, []row{{"Alicia", steam}, {"Alicia", b}}},
		{"the list says nothing about her, then other identifiers", func(r *Recorder, say func(gamelog.Kind, string, IDs), gap func(Who)) {
			say(gamelog.KindEnter, "Alice", all)
			gap(Who{})
			say(gamelog.KindHWID, "Alice", b)
		}, []row{{"Alice", all}, {"Alice", b}}},
		{"joined over this connection: another hardware id is no other person", func(r *Recorder, say func(gamelog.Kind, string, IDs), gap func(Who)) {
			r.Fence("s1", time.Now().Add(-time.Hour))
			say(gamelog.KindEnter, "Alice", a)
			r.CloseAbsent("s1", map[string]Who{"9": {Name: "Alice", IP: "1.1.1.1", IDs: b}}, time.Now(), time.Time{})
			say(gamelog.KindHWID, "Alice", b)
		}, []row{{"Alice", b}}},
		{"the line came before the list", func(r *Recorder, say func(gamelog.Kind, string, IDs), gap func(Who)) {
			say(gamelog.KindEnter, "Alice", steam)
			gap(Who{Name: "Alice", IP: "1.1.1.1", IDs: a})
			gap(Who{Name: "Alice", IP: "1.1.1.1", IDs: b})
		}, []row{{"Alice", steam}, {"Alice", a}, {"Alice", b}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st, err := storetest.Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			r, _ := New(st)
			defer r.Close()
			say := func(kind gamelog.Kind, name string, ids IDs) {
				ip := ""
				if kind == gamelog.KindEnter {
					ip = "1.1.1.1"
				}
				r.TrackAsync("s1", gamelog.Event{Kind: kind, PlayerID: "9", Name: name, IP: ip, HWID: ids.HWID, UUID: ids.UUID, SteamID: ids.SteamID}, time.Now())
				r.Wait()
			}
			gap := func(who Who) {
				r.Fence("s1", time.Now())
				time.Sleep(time.Millisecond)
				r.CloseAbsent("s1", map[string]Who{"9": who}, time.Now(), time.Time{})
				r.Wait()
			}
			tc.do(r, say, gap)
			got, _, err := r.SearchAll("", 50, 0)
			if err != nil {
				t.Fatal(err)
			}
			slices.SortFunc(got, func(a, b Session) int { return int(a.ID - b.ID) })
			if len(got) != len(tc.want) {
				t.Fatalf("%d sessions, want %d: %+v", len(got), len(tc.want), got)
			}
			for k, w := range tc.want {
				if s := got[k]; s.Name != w.name || s.IDs() != w.ids || (s.LeftAt == nil) != (k == len(got)-1) {
					t.Errorf("session %d: %+v, want %+v", k+1, s, w)
				}
			}
		})
	}
}

// The database does not answer while the first list after a connect is looked at: the second try still knows that the
// log missed something.
func TestSessionStaysUnsureWhenTheListIsTriedAgain(t *testing.T) {
	st, err := storetest.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	r, _ := New(st)
	defer r.Close()
	r.Track("s1", gamelog.Event{Kind: gamelog.KindEnter, PlayerID: "9", Name: "Alice", IP: "1.1.1.1", SteamID: "0xA"}, time.Now())
	r.Fence("s1", time.Now())
	time.Sleep(time.Millisecond)
	storetest.FailNth(t, st, 1, func(q string) bool { return strings.HasPrefix(q, "SELECT name, ip, hwid") })
	r.CloseAbsent("s1", map[string]Who{"9": {Name: "Alice", IP: "1.1.1.1"}}, time.Now(), time.Time{})
	r.TrackAsync("s1", gamelog.Event{Kind: gamelog.KindHWID, PlayerID: "9", HWID: "HW-B"}, time.Now())
	r.Wait()
	all, _, err := r.SearchAll("", 10, 0)
	if err != nil || len(all) != 2 {
		t.Fatalf("%v, %d sessions: %+v", err, len(all), all)
	}
}
