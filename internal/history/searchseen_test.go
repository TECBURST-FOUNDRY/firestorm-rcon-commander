// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package history

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/gamelog"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

// newSeen opens a history with one visit for each name, a minute apart, the player ids from 0.
func newSeen(t *testing.T, server string, names ...string) *Recorder {
	t.Helper()
	st, err := storetest.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	r, _ := New(st)
	t.Cleanup(r.Close)
	for i, n := range names {
		r.Track(server, gamelog.Event{Kind: gamelog.KindEnter, PlayerID: fmt.Sprint(i), Name: n, IP: fmt.Sprint("10.0.0.", i)}, time.Now().Add(time.Duration(i-len(names))*time.Minute))
	}
	return r
}

// A player is found by what can be seen of the name, on both databases; the stored name stays as it is.
func TestSearchByTheVisibleName(t *testing.T) {
	var f struct {
		Search []struct {
			What, Name, Typed string
			Found             bool
		}
	}
	raw, err := os.ReadFile("../textsafe/testdata/seen.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &f); err != nil || len(f.Search) == 0 {
		t.Fatal(err)
	}
	var names []string
	for _, c := range f.Search {
		names = append(names, c.Name)
	}
	r := newSeen(t, "s1", names...)
	for i, c := range f.Search {
		for _, unrestricted := range []bool{true, false} {
			rows, total, err := r.Find(context.Background(), Query{Q: c.Typed, Limit: MaxLimit, Allowed: []string{"s1"}, Unrestricted: unrestricted})
			if err != nil {
				t.Fatalf("%s: %v", c.What, err)
			}
			found := false
			for _, s := range rows {
				if s.PlayerID == fmt.Sprint(i) {
					found = true
					if s.Name != c.Name {
						t.Errorf("%s: the stored name changed: %q", c.What, s.Name)
					}
				}
			}
			if found != c.Found || total != len(rows) {
				t.Errorf("%s: %q finds %q: %v (%d rows, total %d)", c.What, c.Typed, c.Name, found, len(rows), total)
			}
		}
	}
}

// Names with and without unseen characters are one list: one order, one total, pages without a gap.
func TestVisibleNamePagesAndKeepsTheRights(t *testing.T) {
	r := newSeen(t, "s1", "Kane", "Ka\u2069ne", "Seth", "KANE2", "K\u200ba\u200bn\u200be", "Kan\u2069")
	r.Track("s2", gamelog.Event{Kind: gamelog.KindEnter, PlayerID: "9", Name: "Ka\u2069ne", IP: "10.0.0.9"}, time.Now())
	var got []string
	for offset := 0; offset < 6; offset += 2 {
		rows, total, err := r.Find(context.Background(), Query{Q: "kane", Limit: 2, Offset: offset, Allowed: []string{"s1"}})
		if err != nil || total != 4 {
			t.Fatalf("total %d, %v", total, err)
		}
		for _, s := range rows {
			got = append(got, s.PlayerID)
		}
	}
	if strings.Join(got, " ") != "4 3 1 0" {
		t.Errorf("pages: %v", got)
	}
	if _, n, _ := r.Search("s2", "kane", 10, 0); n != 1 {
		t.Errorf("one server: %d", n)
	}
	// name and address together, only where addresses may be read
	for q, want := range map[string][2]int{"kane 10.0.0.1": {0, 1}, "10.0.0.1": {0, 1}, "10.0.\u20690.1": {0, 1}} {
		for i, ids := range [][]string{nil, {"s1"}} {
			if _, n, err := r.Find(context.Background(), Query{Q: q, Allowed: []string{"s1"}, Identifiers: ids}); err != nil || n != want[i] {
				t.Errorf("%q with identifiers of %v: %d, want %d (%v)", q, ids, n, want[i], err)
			}
		}
	}
}

// An identifier with an unseen character is found as it is and as it looks.
func TestSearchByAnIdentifierWithUnseenCharacters(t *testing.T) {
	r := newSeen(t, "s1", "Kane")
	r.Track("s1", gamelog.Event{Kind: gamelog.KindHWID, PlayerID: "0", HWID: "HW\u2069-77"}, time.Now())
	for _, q := range []string{"HW\u2069-77", "hw-77"} {
		if _, n, err := r.Find(context.Background(), Query{Q: q, Allowed: []string{"s1"}, Identifiers: []string{"s1"}}); err != nil || n != 1 {
			t.Errorf("%q: %d, %v", q, n, err)
		}
		if _, n, err := r.Find(context.Background(), Query{Q: q, Allowed: []string{"s1"}}); err != nil || n != 0 {
			t.Errorf("%q without the right: %d, %v", q, n, err)
		}
	}
}

// Two letters outside ASCII have a small letter in ASCII.
func TestSearchWithALetterThatBecomesASCII(t *testing.T) {
	r := newSeen(t, "s1", "\u0130stanbul", "Istanbul", "\u212aane", "Izmir")
	for q, want := range map[string]int{"\u0130stanbul": 2, "istanbul": 2, "ISTANBUL": 2, "kane": 1, "\u212aane": 1, "izmir": 1} {
		if _, n, err := r.Find(context.Background(), Query{Q: q, Allowed: []string{"s1"}}); err != nil || n != want {
			t.Errorf("%q: %d, want %d (%v)", q, n, want, err)
		}
	}
}

// Nothing but unseen characters is neither everybody nor nobody: it finds the names that hold it.
func TestSearchForNothingToSee(t *testing.T) {
	r := newSeen(t, "s1", "Kane", "\u2069\u202e", "\x01", "Ka\u2069ne")
	for q, want := range map[string]int{"\u2069\u202e": 1, "\u2069": 2, "\x01": 1, "\u200b": 0, " ": 4} {
		if _, n, err := r.SearchAll(q, 10, 0); err != nil || n != want {
			t.Errorf("%q finds %d, want %d (%v)", q, n, want, err)
		}
	}
	if _, _, err := r.SearchAll(strings.Repeat("a_", 2000), 10, 0); err != nil {
		t.Errorf("a long text: %v", err)
	}
}

// BenchmarkSearchLargeHistory is the search over 500,000 visits of 50,000 players, first with names of ASCII alone, then
// with a letter outside ASCII in every name. It is no part of the normal suite (docs/database.md has the numbers):
//
//	go test -run '^$' -bench SearchLargeHistory -benchtime 5x ./internal/history
func BenchmarkSearchLargeHistory(b *testing.B) {
	st, err := storetest.Open(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	r, _ := New(st)
	defer func() { r.Close(); st.Close() }()
	const visits, players = 500_000, 50_000
	tx, err := st.DB.Begin()
	if err != nil {
		b.Fatal(err)
	}
	for lo := 0; lo < visits; lo += 1000 {
		var args []any
		for i := lo; i < lo+1000; i++ {
			c := i * 7 % players
			args = append(args, fmt.Sprintf("srv-%02d", c%20), fmt.Sprint(i%64), fmt.Sprint("Player", c), fmt.Sprintf("10.%d.%d.%d", c>>16, c>>8&255, c&255),
				fmt.Sprintf("HWID%036X", c*7919), fmt.Sprintf("UUID%032X", c), fmt.Sprintf("0x01100001%08X", c), store.Time(time.Now().Add(time.Duration(i-visits)*time.Minute)))
		}
		if _, err := tx.Exec(`INSERT INTO player_sessions(server_id,player_id,name,team,ip,hwid,uuid,steam_id,joined_at) VALUES `+
			strings.TrimSuffix(strings.Repeat("(?,?,?,'GDI',?,?,?,?,?),", 1000), ","), args...); err != nil {
			b.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		b.Fatal(err)
	}
	// "apart": in many names these letters come in this order but not together, so the database leaves many rows to Go
	for _, names := range []string{"ascii", "others"} {
		for _, c := range [][2]string{{"player", "Player12345"}, {"nobody", "Nobody"}, {"address", "10.0.4.7"}, {"apart", "p1"}} {
			b.Run(names+"/"+c[0], func(b *testing.B) {
				for b.Loop() {
					if _, _, err := r.Find(context.Background(), Query{Q: c[1], Unrestricted: true}); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
		if _, err := st.DB.Exec(`UPDATE player_sessions SET name=name||'é'`); err != nil {
			b.Fatal(err)
		}
	}
}
