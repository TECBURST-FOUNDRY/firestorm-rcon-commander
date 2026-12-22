// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package auth

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// N1: a collision can make a counter stricter, never reset it: with a tiny table every key shares slots, and nothing
// that other keys do reopens a closed gate before its window ends.
func TestN1CollisionsOnlyTightenALimit(t *testing.T) {
	t.Parallel()
	s, _, _ := setup(t)
	c := newClock(s)
	s.useSlotCount(4)
	// Collisions are wanted in the username table only: with four pair slots the pair lock now and then refuses the last
	// attempts below, they then do not count for the username, its wait passes, and the gate is rightly open.
	s.client, s.pair = newCounters(SlotsPerClass), newCounters(SlotsPerClass)
	for i := 0; i < s.UserFreeFails+2; i++ {
		c.add(31 * time.Second)
		login(s, ip4(i), "admin", "wrong", "")
	}
	if _, err := login(s, ip4(60), "admin", "wrong", ""); !errors.Is(err, ErrThrottled) {
		t.Fatalf("gate closed: %v", err)
	}
	for i := 0; i < 1500; i++ {
		login(s, ip4(100+i%90), fmt.Sprintf("n%d", i), "x", "")
		if _, err := login(s, ip4(61), "admin", "x", ""); !errors.Is(err, ErrThrottled) {
			t.Fatalf("attempt %d: gate reopened by other keys: %v", i, err)
		}
	}
}

// N1: memory is fixed: the counter tables do not grow with the number of keys.
func TestN1CounterTablesHaveAFixedSize(t *testing.T) {
	t.Parallel()
	s, _, _ := setup(t)
	before := s.slotCount()
	if before != SlotsPerClass {
		t.Fatalf("slots per class: %d, want %d", before, SlotsPerClass)
	}
	for i := 0; i < 100000; i++ {
		s.attempt(attemptKeys{client: fmt.Sprint("c:", i), pair: fmt.Sprint("p:", i), user: fmt.Sprint("u:", i)})
	}
	if s.slotCount() != before {
		t.Fatalf("the tables grew: %d", s.slotCount())
	}
}

// m-d: a client lock that starts on the same failure as a pair lock is reported too.
func TestMdLockReportsEveryLimitReached(t *testing.T) {
	t.Parallel()
	s, _, _ := setup(t)
	s.ClientMaxFails = s.MaxFails
	var got LoginResult
	for i := 0; i < s.MaxFails; i++ {
		got, _ = login(s, "198.51.100.1", "admin", "wrong", "")
	}
	if !strings.Contains(got.LockStarted, "pair") || !strings.Contains(got.LockStarted, "client") {
		t.Fatalf("both locks started on this failure: %q", got.LockStarted)
	}
	if len(got.Locks) != 2 || got.Locks[0].Fails != s.MaxFails {
		t.Fatalf("the lock rows carry the count: %+v", got.Locks)
	}
}
