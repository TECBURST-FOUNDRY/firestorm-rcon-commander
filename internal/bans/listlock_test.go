// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package bans

import (
	"sync"
	"testing"
	"time"
)

// A running List (its redaction of a long text) must not make Match wait: Match enforces the bans on every join.
func TestMatchDoesNotWaitForList(t *testing.T) {
	s, _ := newSvc(t)
	if _, err := s.Create(Input{Name: "Troll", Identity: Identity{HWID: "ABC"}, Reason: "cheat"}); err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	inRedact, release := make(chan struct{}), make(chan struct{})
	go s.List(Filter{Q: "x", Identifiers: func(*Ban) bool { return false },
		Redact: func(s string) string { once.Do(func() { close(inRedact) }); <-release; return s }})
	defer close(release)
	<-inRedact
	got := make(chan *Ban, 1)
	go func() { got <- s.Match("a", nil, Identity{HWID: "abc"}) }()
	select {
	case b := <-got:
		if b == nil {
			t.Fatal("no match")
		}
	case <-time.After(time.Second):
		t.Fatal("Match waits for a List that is still redacting")
	}
	// the write side (a new ban) is not held up either
	done := make(chan struct{})
	go func() { s.Create(Input{Identity: Identity{HWID: "Z"}, Reason: "r"}); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Create waits for a List")
	}
}
