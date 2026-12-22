// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package bans

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

// Review 2, F14: the shutdown writes the hit counters that still wait (cmd/rcon-commander/main.go calls FlushHits),
// but only for a limited time: a database that is slow or away does not hold the program for a statement deadline
// per ban.
func TestFlushHitsHasATotalLimit(t *testing.T) {
	old := flushLimit
	flushLimit = 100 * time.Millisecond
	defer func() { flushLimit = old }()
	s, _ := newSvc(t)
	for i := 0; i < 100; i++ {
		b, err := s.Create(Input{Identity: Identity{HWID: fmt.Sprint("h", i)}, Reason: "r"})
		if err != nil {
			t.Fatal(err)
		}
		s.RecordHit(b.ID)
	}
	storetest.Fail(t, s.db, func(q string) bool { // a database that takes 20 ms and then gives up
		if strings.Contains(q, "UPDATE bans SET hits") {
			time.Sleep(20 * time.Millisecond)
			return true
		}
		return false
	})
	start := time.Now()
	s.FlushHits()
	if d := time.Since(start); d > time.Second {
		t.Errorf("FlushHits took %v with a limit of %v (100 bans at 20 ms: 2 s without it)", d, flushLimit)
	}
}
