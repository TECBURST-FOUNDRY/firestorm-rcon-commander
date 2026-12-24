// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package chatmod

import (
	"bytes"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/chatmod/chatmodtest"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/secretbox"
)

// After a restart while the service does not answer the sender only asks for its name and never reaches a check: ready
// rows must still age out like those of a stopped sender.
func TestReadyChecksAgeOutWhileTheServiceIsNeitherVerifiedNorReachable(t *testing.T) {
	e := newEnv(t)
	e.pump()
	id := e.rawRow("", "srv1", CheckReady, map[string]string{"request": "{}", "messages": "[]"})
	e.fake.Close()
	box, _ := secretbox.NewFromKey(bytes.Repeat([]byte{9}, 32))
	s2, err := New(Options{DB: e.st, Box: box, Keyer: e.keyer, Clock: e.clock.Now})
	if err != nil {
		t.Fatal(err)
	}
	for h := 0; h < 72; h++ {
		e.clock.Add(time.Hour)
		for i := 0; i < 5 && s2.Step(t.Context()); i++ {
		}
		if _, err := s2.Keep(); err != nil {
			t.Fatal(err)
		}
	}
	if got := e.state(id); got != "" {
		t.Errorf("the ready row is still there after 72 hours (state %q)", got)
	}
}

// A service that was not asked yet (the first Keep after a start) does not count as down: only a failed question does.
func TestChecksOfAServiceNotAskedYetAreNotDropped(t *testing.T) {
	e := newEnv(t)
	e.pump()
	id := e.rawRow("", "srv1", CheckReady, map[string]string{"request": "{}", "messages": "[]"})
	box, _ := secretbox.NewFromKey(bytes.Repeat([]byte{9}, 32))
	s2, err := New(Options{DB: e.st, Box: box, Keyer: e.keyer, Clock: e.clock.Now})
	if err != nil {
		t.Fatal(err)
	}
	e.clock.Add(48 * time.Hour)
	if _, err := s2.Keep(); err != nil {
		t.Fatal(err)
	}
	if e.state(id) != CheckReady {
		t.Errorf("a ready row went before the service was asked at all")
	}
}

// A service that is busy for days while a deletion waits: the deletion goes first each time, so the sender never reaches a
// check. The ready rows must age out all the same.
func TestReadyChecksAgeOutBehindADeletionThatNeverGetsThrough(t *testing.T) {
	e := newEnv(t)
	e.pump()
	tx, _ := e.st.DB.Begin()
	if err := QueueCheckDeletion(tx, "an-old-check", e.clock.Now()); err != nil {
		t.Fatal(err)
	}
	tx.Commit()
	id := e.rawRow("", "srv1", CheckReady, map[string]string{"request": "{}", "messages": "[]"})
	for range 2000 {
		e.fake.Enqueue(chatmodtest.Reply{Status: 503})
	}
	for range 72 * 4 {
		e.clock.Add(15 * time.Minute)
		for i := 0; i < 5 && e.s.Step(t.Context()); i++ {
		}
		if _, err := e.s.Keep(); err != nil {
			t.Fatal(err)
		}
	}
	if n := e.count(`SELECT COUNT(*) FROM chat_checks WHERE id=?`, id); n != 0 {
		t.Errorf("the row is still there after three days, state %q", e.state(id))
	}
	if n := e.count(`SELECT COUNT(*) FROM chat_deletions WHERE payload='an-old-check' AND done_at=''`); n != 1 {
		t.Errorf("the deletion is gone: %d", n)
	}
}
