// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package chatmod

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/chatmod/chatmodtest"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

// steps runs the sender while it has something to do, at most n times, without moving the clock.
func (e *env) steps(n int) int {
	e.t.Helper()
	did := 0
	for i := 0; i < n && e.s.Step(context.Background()); i++ {
		did++
	}
	return did
}

func updatesOf(table string) func(string) bool {
	return func(q string) bool { return strings.HasPrefix(q, "UPDATE "+table) }
}

// When the unsent checks went, the intake that closed itself because of them opens again.
func TestAFullIntakeOpensAgainWhenTheUnsentChecksAreGone(t *testing.T) {
	e := newEnv(t)
	e.pump()
	for i := 0; i < MaxUnsent; i++ {
		e.rawRow("", "srv1", CheckReady, map[string]string{"request": "{}", "messages": "[]"})
	}
	e.say("1", "one too many") // the intake notices that it is full
	if id := e.say("1", "still full"); id != "" {
		t.Fatalf("taken while full: %s", id)
	}
	e.st.DB.Exec(`DELETE FROM chat_checks`)
	e.say("1", "the first look at the table opens it") // observed while it still says full; the sweep counts again
	if id := e.say("1", "hello again"); id == "" {
		t.Fatal("the intake stays closed after the unsent rows are gone")
	}
}

// Rows that wait in the table but in no conversation in memory (the answer of a commit was lost, or making the rows ready
// failed) are sent with the context they have; rows whose conversation is still running are not touched.
func TestWaitingRowsNothingInMemoryAdvancesAreMadeReady(t *testing.T) {
	e := newEnv(t)
	e.pump()
	running := e.say("1", "the conversation goes on")
	lost := e.say("2", "this one lost its place in memory")
	e.s.opMu.Lock()
	for _, c := range e.s.convs {
		c.waiting = c.waiting[:1] // only the first still waits in memory
	}
	e.s.opMu.Unlock()
	e.s.Sync()
	if e.state(running) != CheckWaiting {
		t.Fatalf("a row that waits in memory was taken: %s", e.state(running))
	}
	if e.state(lost) != CheckReady {
		t.Fatalf("a row nothing advances stays waiting: %s", e.state(lost))
	}
	e.pump()
	if e.state(lost) != CheckScored {
		t.Fatalf("it was not sent: %s", e.state(lost))
	}
}

func TestAnAnswerTheDatabaseCannotStoreIsNotAskedForAgainAtOnce(t *testing.T) {
	t.Run("deletion done", func(t *testing.T) {
		e := newEnv(t)
		e.pump()
		e.queueDeletion()
		storetest.Fail(t, e.st, updatesOf("chat_deletions"))
		if e.steps(100) > 2 {
			t.Fatal("a hot loop")
		}
		if n := len(e.fake.CallsTo("POST", "/v1/authors/delete")); n != 1 {
			t.Fatalf("%d requests without the clock moving", n)
		}
		storetest.Heal(e.st)
		e.clock.Add(maxBackoff)
		e.pump()
		if e.deletionsDone() != 1 {
			t.Fatal("it was not marked done when the database worked again")
		}
	})
	t.Run("deletion refused", func(t *testing.T) {
		e := newEnv(t)
		e.pump()
		if _, err := e.st.DB.Exec(`INSERT INTO chat_deletions(kind,payload,created_at) VALUES('authors','not json','')`); err != nil {
			t.Fatal(err)
		}
		storetest.Fail(t, e.st, updatesOf("chat_deletions"))
		if e.steps(100) > 2 {
			t.Fatal("a hot loop")
		}
	})
	t.Run("check scored", func(t *testing.T) {
		e := newEnv(t)
		e.pump()
		id := e.ready("hello there")
		storetest.Fail(t, e.st, func(q string) bool { return strings.HasPrefix(q, "UPDATE chat_checks SET state=?, scored_at") })
		if e.steps(100) > 2 {
			t.Fatal("a hot loop")
		}
		if n := len(e.fake.CallsTo("POST", "/v1/checks")); n != 1 {
			t.Fatalf("%d requests without the clock moving", n)
		}
		storetest.Heal(e.st)
		e.clock.Add(maxBackoff)
		e.pump()
		if e.state(id) != CheckScored {
			t.Fatalf("not stored when the database worked again: %s", e.state(id))
		}
	})
	t.Run("check refused", func(t *testing.T) {
		e := newEnv(t)
		e.pump()
		e.ready("hello there")
		for i := 0; i < 20; i++ {
			e.fake.Enqueue(chatmodtest.Reply{Status: 422})
		}
		storetest.Fail(t, e.st, func(q string) bool { return strings.HasPrefix(q, "DELETE FROM chat_check") })
		if e.steps(100) > 2 {
			t.Fatal("a hot loop")
		}
		if n := len(e.fake.CallsTo("POST", "/v1/checks")); n != 1 {
			t.Fatalf("%d requests without the clock moving", n)
		}
	})
	t.Run("verdict sent", func(t *testing.T) {
		e := newEnv(t)
		e.pump()
		id := e.ready("hello there")
		e.pump()
		if _, err := e.s.SetVerdict("srv1", id, "neither", "someone"); err != nil {
			t.Fatal(err)
		}
		storetest.Fail(t, e.st, func(q string) bool { return strings.HasPrefix(q, "UPDATE chat_checks SET verdict_state=?") })
		if e.steps(100) > 2 {
			t.Fatal("a hot loop")
		}
		if n := len(e.fake.CallsTo("PUT", "/v1/checks/"+id+"/review")); n != 1 {
			t.Fatalf("%d requests without the clock moving", n)
		}
	})
	t.Run("check given up", func(t *testing.T) {
		e := newEnv(t)
		e.pump()
		id := e.ready("hello there")
		e.fake.Enqueue(chatmodtest.Reply{Status: 500})
		e.steps(1)
		e.clock.Add(GiveUp + time.Second)
		storetest.Fail(t, e.st, updatesOf("chat_checks"))
		if e.steps(100) > 2 {
			t.Fatal("a hot loop")
		}
		storetest.Heal(e.st)
		e.clock.Add(maxBackoff)
		e.pump()
		if e.state(id) != CheckFailed {
			t.Fatalf("not given up when the database worked again: %s", e.state(id))
		}
		if e.count(`SELECT COUNT(*) FROM chat_deletions WHERE kind='check' AND payload=?`, id) != 1 {
			t.Fatal("its deletion was not queued")
		}
	})
}

// A list that cannot be read stops the step: nothing behind it is sent.
func TestAnUnreadableListOfDeletionsStopsTheStep(t *testing.T) {
	e := newEnv(t)
	e.pump()
	e.ready("hello there")
	storetest.Fail(t, e.st, func(q string) bool { return strings.Contains(q, "FROM chat_deletions") })
	if e.s.Step(context.Background()) {
		t.Fatal("it went on")
	}
	if n := len(e.fake.CallsTo("POST", "/v1/checks")); n != 0 {
		t.Fatalf("a check went out although the deletions could not be read: %d", n)
	}
}

// Items that fail wait; they never hold back the ones behind them, however many there are.
func TestItemsThatFailForGoodNeverBlockTheOnesBehindThem(t *testing.T) {
	const failing = 60 // more than a page
	t.Run("deletions", func(t *testing.T) {
		e := newEnv(t)
		e.pump()
		for i := 0; i < failing; i++ {
			id, _ := newID()
			QueueCheckDeletion(e.st.DB, id, e.clock.Now())
			e.fake.Enqueue(chatmodtest.Reply{Status: 500})
		}
		e.queueDeletion() // the last one is fine
		e.steps(failing)
		if e.deletionsDone() != 0 {
			t.Fatal("something went through")
		}
		e.s.Step(context.Background())
		if e.deletionsDone() != 1 {
			t.Fatalf("the item behind %d waiting ones was not sent", failing)
		}
	})
	t.Run("checks", func(t *testing.T) {
		e := newEnv(t)
		e.pump()
		for i := 0; i < failing; i++ {
			id, _ := newID()
			e.rawRow(id, "srv1", CheckReady, map[string]string{"request": rawRequestFor(id), "messages": "[]"})
			e.fake.Enqueue(chatmodtest.Reply{Status: 500})
			e.clock.Add(time.Second) // an order of their own
		}
		last, _ := newID()
		e.rawRow(last, "srv1", CheckReady, map[string]string{"request": rawRequestFor(last), "messages": "[]"})
		e.steps(failing)
		if e.state(last) != CheckReady {
			t.Fatal("the last one was sent too early")
		}
		e.s.Step(context.Background())
		if e.state(last) != CheckScored {
			t.Fatalf("the check behind %d waiting ones was not sent: %s", failing, e.state(last))
		}
	})
}

func rawRequestFor(id string) string {
	return fmt.Sprintf(`{"id":%q,"source":"s-0123456789abcdef","channel":"all","messages":[{"author":"1","seconds":0,"text":"hello","target":true}],"author_keys":{"1":["k_%032x"]}}`, id, 1)
}

// The wait of an item goes when its row goes.
func TestTheWaitOfAnItemGoesWhenItsRowGoes(t *testing.T) {
	e := newEnv(t)
	e.pump()
	id := e.ready("hello there")
	e.fake.Enqueue(chatmodtest.Reply{Status: 500})
	e.steps(1)
	QueueCheckDeletion(e.st.DB, id, e.clock.Now())
	e.fake.Enqueue(chatmodtest.Reply{Status: 500})
	e.steps(2)
	e.s.mu.Lock()
	before := len(e.s.backoff)
	e.s.mu.Unlock()
	if before != 2 {
		t.Fatalf("%d waits", before)
	}
	if _, err := e.s.Discard(); err != nil {
		t.Fatal(err)
	}
	e.st.DB.Exec(`DELETE FROM chat_deletions`)
	e.s.Step(context.Background())
	e.s.mu.Lock()
	left := len(e.s.backoff)
	e.s.mu.Unlock()
	if left != 0 {
		t.Fatalf("%d waits of rows that are gone", left)
	}
}

func TestRefusedDeletionsAreSentAgainOnRequest(t *testing.T) {
	e := newEnv(t)
	e.pump()
	e.queueDeletion()
	e.fake.Enqueue(chatmodtest.Reply{Status: 422})
	e.pump()
	if st := e.status(); len(st.Refused) != 1 || st.Pending != 0 {
		t.Fatalf("%+v", st)
	}
	n, err := e.s.ResendRefused()
	if err != nil || n != 1 {
		t.Fatalf("%d %v", n, err)
	}
	e.pump()
	if e.deletionsDone() != 1 || len(e.status().Refused) != 0 {
		t.Fatalf("%d done, %+v", e.deletionsDone(), e.status())
	}
	if n, _ := e.s.ResendRefused(); n != 0 {
		t.Fatalf("%d", n)
	}
}
