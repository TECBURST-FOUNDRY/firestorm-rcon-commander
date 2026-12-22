// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package config

import (
	"strings"
	"testing"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

// Review 2, F10 (S8): a commit whose answer is lost may or may not have happened: the roles and bindings in memory are
// marked stale at once, and read again until the truth is known.
func TestCommitWhoseAnswerIsLostMarksTheServicesStale(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	storetest.FailCommit(t, e.st)
	_, ps := e.run(strings.Replace(roleFile, "%s", "Lost", 1))
	if len(ps) == 0 {
		t.Fatal("a commit without an answer was reported as done")
	}
	if !e.rb.Stale() {
		t.Fatal("the snapshot is not marked stale after a commit of unknown outcome: what could grant access is not held back")
	}
}

// Review 2, F10 (S8): while the snapshot is stale, no change is planned on it (it could grant what is not there).
func TestNothingIsPlannedOnAStaleSnapshot(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	storetest.Fail(t, e.st, func(q string) bool { return strings.Contains(q, "FROM bindings") }) // the re-read cannot succeed
	e.rb.MarkStale()
	_, ps := e.run(strings.Replace(roleFile, "%s", "Planned", 1))
	if len(ps) == 0 || ps[0].Code != "database" {
		t.Fatalf("a change was planned on a stale snapshot: %+v", ps)
	}
	if e.hasRole("Planned") {
		t.Fatal("the role was created")
	}
}
