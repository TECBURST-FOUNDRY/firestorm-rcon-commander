// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package chatmod

import (
	"context"
	"testing"
	"time"
)

// waitFor polls until cond holds, for at most five seconds.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

func (e *env) checks() int { return e.count(`SELECT COUNT(*) FROM chat_checks`) }

// Hold takes in what was observed before it: the last words of a person that is about to be erased are rows by then, so the
// erasure finds them.
func TestHoldTakesInWhatWasObservedBeforeIt(t *testing.T) {
	e := newEnv(t)
	e.pump()
	id := e.s.Observe(e.snapshot("srv1", "all", "1", "the last words of the person to be erased"))
	if id == "" {
		t.Fatal("not taken")
	}
	release := e.s.Hold()
	defer release()
	if e.state(id) == "" {
		t.Fatal("the message is not a row while held")
	}
	keys := e.keyer.AuthorKeys("uuid-alpha", "", "0x0110000100000001")
	refs, err := ChecksOfAuthors(e.st.DB, keys)
	if err != nil {
		t.Fatal(err)
	}
	if len(refs) != 1 {
		t.Fatalf("the erasure sees %d checks of the person", len(refs))
	}
	if len(e.s.in) != 0 {
		t.Fatalf("%d items are still queued", len(e.s.in))
	}
}

// The intake goroutine takes nothing out of the queue before it holds opMu: an item in its hand would escape the drain of
// whoever holds opMu.
func TestTheIntakeLeavesTheQueueToWhoeverHoldsTheOperationLock(t *testing.T) {
	e := newEnv(t)
	e.pump()
	e.s.Start(context.Background())
	defer e.s.Close()
	e.s.opMu.Lock()
	id := e.s.Observe(e.snapshot("srv1", "all", "1", "hello"))
	if id == "" {
		e.s.opMu.Unlock()
		t.Fatal("not taken")
	}
	time.Sleep(100 * time.Millisecond)
	queued := len(e.s.in)
	e.s.opMu.Unlock()
	if queued != 1 {
		t.Fatalf("%d items in the queue while opMu was held: the intake took one out", queued)
	}
	waitFor(t, "the row", func() bool { return e.state(id) != "" })
}

// Nothing is lost: many items, a hold for a long time, and a close.
func TestNoObservedMessageWaitsForEverInTheQueue(t *testing.T) {
	e := newEnv(t)
	e.pump()
	e.s.Start(context.Background())
	for i := 0; i < 40; i++ {
		e.s.Observe(e.snapshot("srv1", "all", "1", "message"))
	}
	waitFor(t, "40 rows", func() bool { return e.checks() == 40 })

	release := e.s.Hold()
	for i := 0; i < 3; i++ {
		e.s.Observe(e.snapshot("srv1", "all", "2", "while held"))
	}
	time.Sleep(50 * time.Millisecond)
	if e.checks() != 40 {
		t.Fatalf("something was taken in while held: %d rows", e.checks())
	}
	release()
	waitFor(t, "the items observed while held", func() bool { return e.checks() == 43 })

	e.s.Observe(e.snapshot("srv1", "all", "3", "last"))
	e.s.Close() // what is still queued is written before Close returns
	if e.checks() != 44 {
		t.Fatalf("%d rows after Close", e.checks())
	}
}
