// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package chatmod

import (
	"bytes"
	"testing"
	"time"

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
