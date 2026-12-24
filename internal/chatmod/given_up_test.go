// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package chatmod

import (
	"errors"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
)

// A check with a verdict that was tried for ten minutes is given up like any other: the service may hold it, so its
// deletion is queued.
func TestAGivenUpCheckWithAVerdictQueuesItsDeletion(t *testing.T) {
	e := newEnv(t)
	e.pump()
	tried := store.Time(e.clock.Now().Add(-11 * time.Minute))
	id := e.rawRow("", "srv1", CheckReady, map[string]string{"request": "{}", "messages": "[]", "first_try_at": tried,
		"verdict": "abuse", "verdict_by": "x", "verdict_at": store.Time(e.clock.Now()), "verdict_state": VerdictQueued})
	e.pump()
	if e.state(id) != CheckFailed {
		t.Fatalf("state %s", e.state(id))
	}
	if n := e.count(`SELECT COUNT(*) FROM chat_deletions WHERE kind=? AND payload=?`, DeleteCheck, id); n != 1 {
		t.Fatalf("%d deletions queued", n)
	}
	// the decision is not reported as queued or sent for a check that is no longer there
	if v := e.count(`SELECT COUNT(*) FROM chat_checks WHERE id=? AND verdict_state=?`, id, VerdictQueued); v != 0 {
		t.Errorf("the verdict of a failed check still says queued")
	}
	if n := e.count(`SELECT COUNT(*) FROM chat_deletions WHERE payload=? AND done_at<>''`, id); n != 1 {
		t.Errorf("the deletion did not go out")
	}
}

// Deciding again on a given-up check queues it anew and takes the open deletion back; the verdict goes out once it is
// scored.
func TestDecidingAgainOnAGivenUpCheckWithAVerdictQueuesItAnew(t *testing.T) {
	e := newEnv(t)
	e.pump()
	tried := store.Time(e.clock.Now().Add(-11 * time.Minute))
	id := e.rawRow("", "srv1", CheckReady, map[string]string{"request": "{}", "messages": "[]", "first_try_at": tried,
		"verdict": "abuse", "verdict_by": "x", "verdict_at": store.Time(e.clock.Now()), "verdict_state": VerdictQueued})
	e.s.Step(t.Context())
	if e.state(id) != CheckFailed {
		t.Fatalf("state %s", e.state(id))
	}
	if n := e.count(`SELECT COUNT(*) FROM chat_deletions WHERE payload=? AND done_at=''`, id); n != 1 {
		t.Fatalf("%d open deletions before deciding again", n)
	}
	if _, err := e.s.SetVerdict("srv1", id, "spam", "mod"); err != nil {
		t.Fatal(err)
	}
	if e.state(id) != CheckReady {
		t.Fatalf("state %s", e.state(id))
	}
	if n := e.count(`SELECT COUNT(*) FROM chat_deletions WHERE payload=? AND done_at=''`, id); n != 0 {
		t.Fatalf("%d open deletions", n)
	}
	if n := e.count(`SELECT COUNT(*) FROM chat_checks WHERE id=? AND verdict_state=?`, id, VerdictQueued); n != 1 {
		t.Fatalf("the new verdict is not queued")
	}
}

// A verdict on a failed check keeps the trace that the service may hold it: switching off afterwards queues the deletion.
func TestAVerdictOnAFailedCheckThenSwitchingOffQueuesItsDeletion(t *testing.T) {
	e := newEnv(t)
	e.pump()
	tried := store.Time(e.clock.Now().Add(-20 * time.Minute))
	id := e.rawRow("", "srv1", CheckFailed, map[string]string{"request": "{}", "messages": "[]", "first_try_at": tried})
	tx, _ := e.st.DB.Begin()
	QueueCheckDeletion(tx, id, e.clock.Now())
	tx.Commit()
	if _, err := e.s.SetVerdict("srv1", id, "abuse", "mod"); err != nil {
		t.Fatal(err)
	}
	if err := e.s.Save(SaveInput{Enabled: false, URL: e.fake.URL}); err != nil {
		t.Fatal(err)
	}
	if e.count(`SELECT COUNT(*) FROM chat_checks WHERE id=?`, id) == 0 && e.count(`SELECT COUNT(*) FROM chat_deletions WHERE payload=? AND done_at=''`, id) == 0 {
		t.Errorf("the check was tried at the service, its row went and no deletion is queued")
	}
}

// A ready check that was tried may be stored at the service: it counts as held, so a move needs the confirmation.
func TestATriedReadyCheckHoldsTheService(t *testing.T) {
	e := newEnv(t)
	e.pump()
	e.rawRow("", "srv1", CheckReady, map[string]string{"request": "{}", "messages": "[]", "first_try_at": store.Time(e.clock.Now())})
	if err := e.s.markUsed(Origin(e.s.cfg.base)); err != nil {
		t.Fatal(err)
	}
	err := e.s.Save(SaveInput{Enabled: true, URL: "https://other.example.org", Key: ptr("another-key")})
	if !errors.Is(err, ErrServiceInUse) {
		t.Errorf("move: %v", err)
	}
}

// A decision on a failed check while nothing can be sent waits for the sender: its ten minutes begin with the next try.
func TestADecisionWhileNothingCanBeSentIsTriedAfterwards(t *testing.T) {
	e := newEnv(t)
	e.pump()
	tried := store.Time(e.clock.Now().Add(-20 * time.Minute))
	id := e.rawRow("", "srv1", CheckFailed, map[string]string{"request": "{}", "messages": "[]", "first_try_at": tried})
	e.s.stop(StateUnauthorized, e.clock.Now())
	if _, err := e.s.SetVerdict("srv1", id, "abuse", "mod"); err != nil {
		t.Fatal(err)
	}
	e.pump()
	e.clock.Add(GiveUp + 10*time.Minute)
	e.pump() // the service takes the key again
	if n := len(e.fake.CallsTo("POST", "/v1/checks")); n == 0 {
		t.Errorf("given up without one try after the decision, state %q", e.state(id))
	}
}
