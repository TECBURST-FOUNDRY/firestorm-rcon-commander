// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package chatmod

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/chatmod/chatmodtest"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

// A request that starts while somebody waits for the sender's lock (Hold, Save, Test) is cancelled as it starts: the wait
// is never as long as a request.
func TestARequestThatStartsWhileSomebodyWaitsForTheLockIsCancelled(t *testing.T) {
	e := newEnv(t)
	e.pump()
	before := len(e.fake.Calls())
	e.s.sendMu.Lock() // the sender is in the middle of a step
	got := make(chan struct{})
	go func() { e.s.lockSend(); e.s.sendMu.Unlock(); close(got) }()
	waitFor(t, "the waiter", func() bool {
		e.s.mu.Lock()
		defer e.s.mu.Unlock()
		return e.s.waiters == 1
	})
	e.s.mu.Lock()
	cfg := e.s.cfg
	e.s.mu.Unlock()
	start := time.Now()
	_, r, valid := e.s.getStatus(context.Background(), cfg)
	if valid || r.err == nil {
		t.Errorf("the request went through: %+v", r)
	}
	if time.Since(start) > time.Second {
		t.Errorf("the request took %s", time.Since(start))
	}
	e.s.sendMu.Unlock()
	<-got
	e.s.sendMu.Lock() // lockSend released it again
	e.s.sendMu.Unlock()
	if n := len(e.fake.Calls()) - before; n != 0 {
		t.Errorf("%d requests reached the service", n)
	}
	// without a waiter the same request works
	if _, _, valid := e.s.getStatus(context.Background(), cfg); !valid {
		t.Error("the request does not work without a waiter")
	}
}

// A verdict that is not due (it failed and waits) does not keep the ones behind it from going out.
func TestAVerdictThatIsNotDueDoesNotBlockTheOnesBehindIt(t *testing.T) {
	e := newEnv(t)
	e.pump()
	first := e.ready("first message")
	second := e.ready("second message")
	e.pump()
	if _, err := e.s.SetVerdict("srv1", first, "abuse", "mod"); err != nil {
		t.Fatal(err)
	}
	e.clock.Add(time.Second)
	if _, err := e.s.SetVerdict("srv1", second, "neither", "mod"); err != nil {
		t.Fatal(err)
	}
	e.fake.Enqueue(chatmodtest.Reply{Status: http.StatusInternalServerError})
	e.steps(1) // the first one fails and waits
	if e.count(`SELECT COUNT(*) FROM chat_checks WHERE id=? AND verdict_state=?`, first, VerdictQueued) != 1 {
		t.Fatal("the first verdict is not waiting")
	}
	e.steps(1) // the one behind it goes, with the clock where it is
	if e.count(`SELECT COUNT(*) FROM chat_checks WHERE id=? AND verdict_state=?`, second, VerdictSent) != 1 {
		t.Fatal("the verdict behind the waiting one was not sent")
	}
	e.clock.Add(maxBackoff)
	e.pump()
	if e.count(`SELECT COUNT(*) FROM chat_checks WHERE id=? AND verdict_state=?`, first, VerdictSent) != 1 {
		t.Fatal("the first verdict never went")
	}
}

// A service that answered under another name stays stopped when the old name comes back: only saving the settings again
// confirms it.
func TestOtherClientStaysStoppedWhenTheOldNameComesBack(t *testing.T) {
	e := newEnv(t)
	e.pump()
	id := e.ready("a message")
	e.fake.Enqueue(chatmodtest.Reply{Status: 401})
	e.pump()
	e.fake.SetKeys(map[string]string{testKey: "client-b"})
	e.clock.Add(ProbeEvery)
	e.pump()
	if st := e.status(); st.State != StateOtherClient {
		t.Fatalf("%+v", st)
	}
	sent := len(e.fake.CallsTo("POST", "/v1/checks"))
	e.fake.SetKeys(map[string]string{testKey: testClient})
	for i := 0; i < 3; i++ {
		e.clock.Add(ProbeEvery)
		e.pump()
	}
	if st := e.status(); st.State != StateOtherClient {
		t.Fatalf("the state went on by itself: %+v", st)
	}
	if e.state(id) != CheckReady {
		t.Fatalf("the check was sent: %s", e.state(id))
	}
	if n := len(e.fake.CallsTo("POST", "/v1/checks")) - sent; n != 0 {
		t.Fatalf("%d checks reached the service", n)
	}
}

// A check that cannot be given up because the database does not take it waits with a growing wait instead of trying again
// at every step.
func TestAGivenUpWriteThatFailsWaitsBeforeTheNextTry(t *testing.T) {
	e := newEnv(t)
	e.pump()
	id := e.ready("hello there")
	e.fake.Enqueue(chatmodtest.Reply{Status: http.StatusInternalServerError})
	e.steps(1)
	e.clock.Add(GiveUp + time.Second)
	storetest.Fail(t, e.st, updatesOf("chat_checks"))
	e.steps(1)
	if e.s.due("g:"+id, e.clock.Now()) {
		t.Fatal("no wait after the failed write")
	}
	e.clock.Add(maxBackoff)
	if !e.s.due("g:"+id, e.clock.Now()) {
		t.Fatal("the wait does not end")
	}
	storetest.Heal(e.st)
	e.pump()
	if e.state(id) != CheckFailed {
		t.Fatalf("not given up when the database worked again: %s", e.state(id))
	}
}

// The same visit with an unknown start of the visit: a person who gets a second identifier is still one author, and a
// message that shares one key but would make three is another author. An author never has more than two keys.
func TestSameVisitWithAnUnknownStartAndTheCapOfTwoKeys(t *testing.T) {
	e := newEnv(t)
	e.pump()
	steamA, steamB := "0x0110000100000a01", "0x0110000100000a02"
	say := func(p Player, text string) string {
		e.roster = []Player{p}
		id := e.say(p.ID, text)
		e.clock.Add(time.Second)
		return id
	}
	base := Player{ID: "51", Name: "Vic", Team: "GDI"}
	one := base
	one.UUID = "uuid-vic"
	two := one
	two.SteamID = steamA
	three := one
	three.SteamID = steamB
	say(one, "first, a uuid only")
	say(two, "second, uuid and steam")
	id := say(three, "third, the uuid and another steam")
	e.clock.Add(10 * time.Minute)
	e.s.Sync()
	w := e.wireOf(id)
	if len(w.AuthorKeys) != 2 {
		t.Fatalf("%d authors: %v", len(w.AuthorKeys), w.AuthorKeys)
	}
	if w.Messages[0].Author != w.Messages[1].Author || w.Messages[1].Author == w.Messages[2].Author {
		t.Fatalf("the authors are %s %s %s", w.Messages[0].Author, w.Messages[1].Author, w.Messages[2].Author)
	}
	for n, keys := range w.AuthorKeys {
		if len(keys) > 2 {
			t.Errorf("author %s has %d keys", n, len(keys))
		}
	}
}
