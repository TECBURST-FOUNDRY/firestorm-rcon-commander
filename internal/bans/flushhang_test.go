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

// A database that takes the update and never answers does not hold the shutdown longer than the limit either.
func TestFlushHitsEndsAStatementThatHangs(t *testing.T) {
	old := flushLimit
	flushLimit = 100 * time.Millisecond
	defer func() { flushLimit = old }()
	s, _ := newSvc(t)
	release := storetest.Hang(t, s.db, func(q string) bool { return strings.Contains(q, "UPDATE bans SET hits") })
	s.hitMu.Lock()
	s.hitsFlushing = true // the writer in the background leaves them to FlushHits
	s.hitMu.Unlock()
	for i := 0; i < 3; i++ {
		b, err := s.Create(Input{Identity: Identity{HWID: fmt.Sprint("h", i)}, Reason: "r"})
		if err != nil {
			t.Fatal(err)
		}
		s.RecordHit(b.ID)
	}
	done := make(chan struct{})
	go func() { s.FlushHits(); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		release()
		<-done
		t.Fatalf("FlushHits hangs with a limit of %v", flushLimit)
	}
}
