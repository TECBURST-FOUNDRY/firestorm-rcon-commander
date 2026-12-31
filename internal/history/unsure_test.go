// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package history

import (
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
