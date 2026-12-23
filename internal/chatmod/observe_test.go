// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package chatmod

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/gamelog"
)

// within runs f and fails the test when it does not return in time: Observe must never wait for anything.
func within(t *testing.T, d time.Duration, what string, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); f() }()
	select {
	case <-done:
	case <-time.After(d):
		t.Fatalf("%s did not return within %v", what, d)
	}
}

func TestObserveNeverBlocksAFullQueueDropsAndCounts(t *testing.T) {
	e := newEnv(t) // nothing takes from the queue: no goroutine runs
	for i := 0; i < QueueSize; i++ {
		if id := e.s.Observe(e.snapshot("srv1", gamelog.ChannelAll, "1", "message")); id == "" {
			t.Fatalf("message %d was not taken", i)
		}
	}
	within(t, 2*time.Second, "Observe on a full queue", func() {
		for i := 0; i < 50; i++ {
			if id := e.s.Observe(e.snapshot("srv1", gamelog.ChannelAll, "1", "one too many")); id != "" {
				t.Errorf("taken although the queue is full: %q", id)
			}
		}
	})
	if e.s.Dropped() != 50 {
		t.Fatalf("dropped %d, want 50", e.s.Dropped())
	}
}

func TestObserveHoldsAndWaitsForNoLockOfTheService(t *testing.T) {
	e := newEnv(t)
	// everything the service locks is locked by this test: the settings lock, the intake lock and the sender's lock
	e.s.mu.Lock()
	e.s.opMu.Lock()
	e.s.sendMu.Lock()
	defer e.s.mu.Unlock()
	defer e.s.opMu.Unlock()
	defer e.s.sendMu.Unlock()
	var id string
	within(t, 2*time.Second, "Observe with every lock of the service held", func() {
		id = e.s.Observe(e.snapshot("srv1", gamelog.ChannelAll, "1", "hello"))
	})
	if id == "" {
		t.Fatal("not taken")
	}
	// and a database that does not answer does not matter: Observe never reads it
	e.st.DB.Close()
	within(t, 2*time.Second, "Observe without a database", func() {
		e.s.Observe(e.snapshot("srv1", gamelog.ChannelAll, "1", "hello again"))
	})
}

func TestObserveConcurrentCallsAreSafe(t *testing.T) {
	e := newEnv(t)
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 300; i++ {
				e.s.Observe(e.snapshot("srv1", gamelog.ChannelAll, "1", "x"))
			}
		}()
	}
	wg.Wait()
	if got := e.s.Dropped() + int64(len(e.s.in)); got != 2400 {
		t.Fatalf("taken or dropped %d of 2400", got)
	}
}

func TestOffTakesNothing(t *testing.T) {
	e := newBareEnv(t) // never saved: off
	if id := e.s.Observe(e.snapshot("srv1", gamelog.ChannelAll, "1", "hello")); id != "" || len(e.s.in) != 0 || e.s.Enabled() {
		t.Fatalf("a message was taken while off: %q", id)
	}
}

func TestOnlyTheRightAuthorIsTaken(t *testing.T) {
	e := newEnv(t)
	sn := e.snapshot("srv1", gamelog.ChannelAll, "1", "hello")
	for name, mod := range map[string]func(*Snapshot){
		"the number carries another name": func(s *Snapshot) { s.Name = "Bravo" },
		"the name differs in case":        func(s *Snapshot) { s.Name = "alpha" },
		"the number is not on the server": func(s *Snapshot) { s.PlayerID = "77" },
		"the identifiers are still to be read from the history": func(s *Snapshot) {
			ps := append([]Player(nil), s.Players...)
			ps[0].Restoring = true
			s.Players = ps
		},
		"no UUID, HWID and SteamID": func(s *Snapshot) {
			ps := append([]Player(nil), s.Players...)
			ps[0].UUID, ps[0].SteamID, ps[0].HWID = "", " ", "\t"
			s.Players = ps
		},
		"an empty text":   func(s *Snapshot) { s.Text = "  " },
		"another channel": func(s *Snapshot) { s.Channel = "radio" },
	} {
		c := sn
		mod(&c)
		if id := e.s.Observe(c); id != "" {
			t.Errorf("%s: taken as %s", name, id)
		}
	}
	if len(e.s.in) != 0 {
		t.Fatalf("%d messages queued", len(e.s.in))
	}
	// the same snapshot, untouched, is taken
	if id := e.s.Observe(sn); id == "" {
		t.Fatal("the right author was refused")
	}
	// a player with the number 1 who is somebody else now (numbers are reused)
	e.roster[0] = Player{ID: "1", Name: "Newcomer", UUID: "uuid-new"}
	old := sn
	old.Players = e.roster
	if id := e.s.Observe(old); id != "" {
		t.Fatalf("a message of the earlier owner of the number was taken: %q", id)
	}
}

func TestAPlayerWithoutAnIdentifierIsNotTakenNotEvenAsContext(t *testing.T) {
	e := newEnv(t)
	e.roster = append(e.roster, Player{ID: "9", Name: "Ghost", Team: "GDI"})
	e.say("1", "first")
	if id := e.say("9", "message of a player nobody could ever delete"); id != "" {
		t.Fatalf("taken: %s", id)
	}
	target := e.say("2", "second")
	e.say("1", "third")
	e.say("1", "fourth")
	w := e.wireOf(target)
	for _, m := range w.Messages {
		if strings.Contains(m.Text, "nobody could ever delete") {
			t.Fatalf("the message of a player without identifier is in the context: %v", texts(w))
		}
	}
	if n := e.count(`SELECT COUNT(*) FROM chat_checks WHERE server_id='srv1'`); n != 4 {
		t.Fatalf("%d rows", n)
	}
}

func TestObserveReturnsAUUIDv4(t *testing.T) {
	e := newEnv(t)
	id := e.s.Observe(e.snapshot("srv1", gamelog.ChannelAll, "1", "hello"))
	if len(id) != 36 || id[14] != '4' || !strings.ContainsRune("89ab", rune(id[19])) {
		t.Fatalf("%q", id)
	}
}
