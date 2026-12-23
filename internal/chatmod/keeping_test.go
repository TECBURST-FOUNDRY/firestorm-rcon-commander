// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package chatmod

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

func TestKeepingRules(t *testing.T) {
	base := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	d := func(n float64) time.Time { return base.Add(time.Duration(n * float64(day))) }
	for _, c := range []struct {
		name      string
		row       keepRow
		now       time.Time
		retention int
		down      bool
		goes      bool
	}{
		{"open flagged stays whatever the retention says", keepRow{state: CheckScored, review: "flagged", ts: base, scoredAt: base}, d(400), 7, false, false},
		{"open flagged stays while the sender is down", keepRow{state: CheckScored, review: "flagged", ts: base, scoredAt: base}, d(400), 0, true, false},
		{"undecided sample until expires_at", keepRow{state: CheckScored, review: "sample", ts: base, scoredAt: base, expiresAt: d(30)}, d(29.9), 0, false, false},
		{"undecided sample after expires_at", keepRow{state: CheckScored, review: "sample", ts: base, scoredAt: base, expiresAt: d(30)}, d(30), 0, false, true},
		{"undecided without a date: thirty days after scoring", keepRow{state: CheckScored, ts: base, scoredAt: base}, d(30), 0, false, true},
		{"undecided sample, a shorter retention", keepRow{state: CheckScored, review: "sample", ts: base, scoredAt: base, expiresAt: d(30)}, d(7), 7, false, true},
		{"undecided sample, retention not over", keepRow{state: CheckScored, review: "sample", ts: base, scoredAt: base, expiresAt: d(30)}, d(6.9), 7, false, false},
		{"a longer retention does not keep it longer", keepRow{state: CheckScored, review: "sample", ts: base, scoredAt: base, expiresAt: d(30)}, d(30), 90, false, true},
		{"decided, not flagged: at least a day after the verdict", keepRow{state: CheckScored, review: "sample", ts: base, scoredAt: base, expiresAt: d(30), verdict: "neither", verdictAt: d(29.5)}, d(30.4), 0, false, false},
		{"decided, not flagged: a day later", keepRow{state: CheckScored, review: "sample", ts: base, scoredAt: base, expiresAt: d(30), verdict: "neither", verdictAt: d(29.5)}, d(30.5), 0, false, true},
		{"decided, not flagged, retention over, verdict a minute ago", keepRow{state: CheckScored, review: "borderline", ts: base, scoredAt: base, expiresAt: d(30), verdict: "spam", verdictAt: d(20)}, d(20.01), 7, false, false},
		{"decided flagged: thirty days after scoring", keepRow{state: CheckScored, review: "flagged", ts: base, scoredAt: base, verdict: "abuse", verdictAt: d(1)}, d(29.9), 0, false, false},
		{"decided flagged: after thirty days", keepRow{state: CheckScored, review: "flagged", ts: base, scoredAt: base, verdict: "abuse", verdictAt: d(1)}, d(30), 0, false, true},
		{"decided flagged late: a day after the verdict", keepRow{state: CheckScored, review: "flagged", ts: base, scoredAt: base, verdict: "abuse", verdictAt: d(60)}, d(60.5), 0, false, false},
		{"decided flagged late: and then", keepRow{state: CheckScored, review: "flagged", ts: base, scoredAt: base, verdict: "abuse", verdictAt: d(60)}, d(61), 0, false, true},
		{"decided flagged, retention", keepRow{state: CheckScored, review: "flagged", ts: base, scoredAt: base, verdict: "abuse", verdictAt: d(1)}, d(14), 14, false, true},
		{"failed until thirty days after the message", keepRow{state: CheckFailed, ts: base}, d(29.9), 0, false, false},
		{"failed after thirty days", keepRow{state: CheckFailed, ts: base}, d(30), 0, false, true},
		{"unsent, sender up", keepRow{state: CheckReady, ts: base}, d(3), 0, false, false},
		{"unsent, sender down, a day", keepRow{state: CheckReady, ts: base}, d(1), 0, true, true},
		{"unsent, sender down, not yet a day", keepRow{state: CheckWaiting, ts: base}, d(0.9), 0, true, false},
		{"unsent, retention", keepRow{state: CheckReady, ts: base}, d(7), 7, false, true},
		{"queued verdict, sender down for a day", keepRow{state: CheckScored, review: "flagged", ts: base, scoredAt: base, verdict: "abuse", verdictAt: d(5), vstate: VerdictQueued}, d(6), 0, true, true},
		{"queued verdict, sender up", keepRow{state: CheckScored, review: "flagged", ts: base, scoredAt: base, verdict: "abuse", verdictAt: d(5), vstate: VerdictQueued}, d(6), 0, false, false},
	} {
		if got := c.row.ends(c.now, c.retention, c.down, c.down); got != c.goes {
			t.Errorf("%s: ends=%v, want %v", c.name, got, c.goes)
		}
	}
}

func TestTheHourlyJobKeepsAndRemovesAndDeletesWhatIsEarly(t *testing.T) {
	e := newEnv(t)
	e.pump()
	now := e.clock.Now()
	ts := store.Time(now)
	exp := store.Time(now.Add(30 * day))
	sample := e.rawRow("", "srv1", CheckScored, map[string]string{"review": "sample", "scored_at": ts, "expires_at": exp, "first_try_at": ts})
	flagged := e.rawRow("", "srv1", CheckScored, map[string]string{"review": "flagged", "scored_at": ts, "first_try_at": ts})
	e.st.DB.Exec(`INSERT INTO chat_check_authors(check_id,author,author_key) VALUES(?,1,?)`, sample, key(1))
	e.clock.Add(31 * day)
	// at the end of its time the service lets go by itself: no deletion
	n, err := e.s.Keep()
	if err != nil || n != 1 || e.state(sample) != "" || e.state(flagged) != CheckScored {
		t.Fatalf("%d %v %s %s", n, err, e.state(sample), e.state(flagged))
	}
	if e.count(`SELECT COUNT(*) FROM chat_deletions`) != 0 || e.count(`SELECT COUNT(*) FROM chat_check_authors`) != 0 {
		t.Fatal("a deletion for a check that ends by itself, or an author row that stays")
	}
	// a shorter retention: early, with a deletion of the check
	e2 := newEnv(t)
	e2.s.ret = func() int { return 7 }
	e2.pump()
	now = e2.clock.Now()
	early := e2.rawRow("", "srv1", CheckScored, map[string]string{"review": "sample", "scored_at": store.Time(now), "expires_at": store.Time(now.Add(30 * day)), "first_try_at": store.Time(now)})
	reviewed := e2.rawRow("", "srv1", CheckScored, map[string]string{"review": "sample", "scored_at": store.Time(now), "expires_at": store.Time(now.Add(30 * day)), "verdict": "spam", "verdict_at": store.Time(now), "verdict_state": "sent"})
	e2.clock.Add(8 * day)
	if n, err := e2.s.Keep(); err != nil || n != 2 {
		t.Fatalf("%d %v", n, err)
	}
	e2.pump()
	if len(e2.fake.CallsTo("DELETE", "/v1/checks/"+early)) != 1 || len(e2.fake.CallsTo("DELETE", "/v1/checks/"+reviewed)) != 0 {
		t.Fatalf("%v", e2.fake.CallsTo("DELETE", "/"))
	}
}

func TestNoPlayerTextWithoutARuleForItsEnd(t *testing.T) {
	// every state of a row that holds text has a rule that ends it, but an open flagged one
	base := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	far := base.Add(1000 * day)
	for _, r := range []keepRow{
		{state: CheckWaiting, ts: base}, {state: CheckReady, ts: base}, {state: CheckFailed, ts: base},
		{state: CheckScored, ts: base, scoredAt: base},
		{state: CheckScored, ts: base, scoredAt: base, review: "sample", verdict: "spam", verdictAt: base},
		{state: CheckScored, ts: base, scoredAt: base, review: "flagged", verdict: "spam", verdictAt: base},
	} {
		if !r.ends(far, 0, true, true) {
			t.Errorf("%+v is kept for ever", r)
		}
	}
	if (keepRow{state: CheckScored, review: "flagged", ts: base, scoredAt: base}).ends(far, 1, true, true) {
		t.Error("an open flagged check ended by time")
	}
}

// A verdict on a check that was given up queues it again. While the feature is off nothing sends checks, so the verdict
// is refused (nothing changes) instead of vanishing within the hour.
func TestAVerdictOnAFailedCheckIsRefusedWhileOff(t *testing.T) {
	e := newEnv(t)
	id := e.rawRow("", "srv1", CheckFailed, map[string]string{"messages": `[{"name":"Alpha","team":"GDI","text":"hi","seconds":0,"target":true,"author":1}]`})
	if err := e.s.Save(SaveInput{Enabled: false, URL: e.fake.URL}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.SetVerdict("srv1", id, "neither", "someone"); !errors.Is(err, ErrOff) {
		t.Fatalf("%v", err)
	}
	if e.state(id) != CheckFailed || e.count(`SELECT COUNT(*) FROM chat_checks WHERE verdict<>''`) != 0 {
		t.Fatalf("the refused verdict changed the row: %s", e.state(id))
	}
}

// An old check that a person decides on while the sender is stopped is counted from the verdict, not from the message: it
// does not vanish at the next hourly run, and it goes a day after the verdict.
func TestADecidedFailedCheckIsKeptADayFromTheVerdict(t *testing.T) {
	e := newEnv(t)
	e.fake.SetKeys(map[string]string{}) // the key is refused: the sender stops
	e.pump()
	id := e.rawRow("", "srv1", CheckFailed, map[string]string{"messages": `[{"name":"Alpha","team":"GDI","text":"hi","seconds":0,"target":true,"author":1}]`})
	e.clock.Add(10 * day)
	if _, err := e.s.SetVerdict("srv1", id, "neither", "someone"); err != nil {
		t.Fatal(err)
	}
	if n, err := e.s.Keep(); err != nil || n != 0 {
		t.Fatalf("vanished at once: %d %v", n, err)
	}
	e.clock.Add(UnsentKept + time.Minute)
	if n, err := e.s.Keep(); err != nil || n != 1 {
		t.Fatalf("kept for ever: %d %v", n, err)
	}
}

// The verdict that SetVerdict returns is read in its own transaction: a read that fails answers an error and stores nothing.
func TestAVerdictThatCannotBeReadBackIsNotStored(t *testing.T) {
	e := newEnv(t)
	id := e.rawRow("", "srv1", CheckScored, map[string]string{"messages": `[]`, "review": "flagged"})
	storetest.Fail(t, e.st, func(q string) bool { return strings.HasPrefix(q, "SELECT "+checkCols) })
	if _, err := e.s.SetVerdict("srv1", id, "abuse", "someone"); err == nil {
		t.Fatal("no error")
	}
	storetest.Heal(e.st)
	c, err := e.s.Get("srv1", id)
	if err != nil || c.Verdict != "" || c.VerdictState != "" {
		t.Fatalf("stored although the answer failed: %+v %v", c, err)
	}
}
