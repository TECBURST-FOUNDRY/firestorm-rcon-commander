// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package history

import (
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/gamelog"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

// Review 1 of the PostgreSQL PR, B2: a chat line with NUL and a player name with invalid UTF-8 are stored cleaned.
func TestTextPostgreSQLRefusesIsStoredCleaned(t *testing.T) {
	st, _ := storetest.Open(t.TempDir())
	defer st.Close()
	r, _ := New(st)
	ts := time.Date(2026, 12, 19, 8, 0, 0, 0, time.UTC)
	r.Log("s1", ts, "chat", "CHAT | a\x00b \xff", "")
	r.Track("s1", gamelog.Event{Kind: gamelog.KindEnter, PlayerID: "7", Name: "ev\x00il\xfe"}, ts)
	r.Close()
	es, err := r.DayLog("s1", ts)
	if err != nil || len(es) != 1 || es[0].Text != "CHAT | ab �" {
		t.Fatalf("%+v %v", es, err)
	}
	got, _, _ := r.Search("s1", "", 10, 0)
	if len(got) != 1 || got[0].Name != "evil�" {
		t.Fatalf("a player with such a name must get a session row: %+v", got)
	}
}

// B2: one line the database refuses does not take the other lines of the batch with it.
func TestModLogBatchKeepsTheGoodLines(t *testing.T) {
	storetest.SkipOnPostgres(t, "the refusing row is made with a SQLite trigger")
	st, _ := storetest.Open(t.TempDir())
	defer st.Close()
	if _, err := st.DB.Exec(`CREATE TRIGGER refuse BEFORE INSERT ON modlog WHEN NEW.text = 'bad' BEGIN SELECT RAISE(ABORT, 'refused'); END`); err != nil {
		t.Fatal(err)
	}
	r, _ := New(st)
	ts := time.Date(2026, 12, 19, 8, 0, 0, 0, time.UTC)
	r.Log("s1", ts, "chat", "one", "")
	r.Log("s2", ts, "chat", "bad", "")
	r.Log("s1", ts, "chat", "two", "")
	r.Close()
	a, _ := r.DayLog("s1", ts)
	if len(a) != 2 {
		t.Fatalf("the good lines were lost: %+v", a)
	}
}
