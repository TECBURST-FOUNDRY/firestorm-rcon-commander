// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package rbac

import (
	"strings"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

// removeWhileReadIsUnderWay holds the next read of the bindings (its answer is on the way) and removes the binding
// meanwhile; read starts the read that is held.
func removeWhileReadIsUnderWay(t *testing.T, s *Service, id int64, start func()) {
	t.Helper()
	hit, release := storetest.PauseAfter(t, func(q string) bool { return strings.Contains(q, "SELECT id,role_id,subject") })
	start()
	<-hit
	done := make(chan error, 1)
	go func() { done <- s.RemoveBindingBy(nil, id) }()
	time.Sleep(150 * time.Millisecond) // a removal that is not held back by the read is through by now
	release()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// Review 2, F3: the background re-read of a stale snapshot must not bring a removed right back with an older answer.
func TestStaleLoopDoesNotOverwriteANewerSnapshot(t *testing.T) {
	s, _ := newSvc(t)
	b, err := s.AddBinding(RoleModerator, UserSubject("mod"), AllScope)
	if err != nil {
		t.Fatal(err)
	}
	removeWhileReadIsUnderWay(t, s, b.ID, func() { s.MarkStale() })
	eventually(t, "fresh", func() bool { return !s.Stale() })
	time.Sleep(200 * time.Millisecond)
	if canKick(s, "mod") {
		t.Errorf("the removed binding grants again (snapshot stale=%v)", s.Stale())
	}
}

// Review 2, F3: Reload (the first-run setup, the config rebuild) has the same gap.
func TestReloadDoesNotOverwriteANewerSnapshot(t *testing.T) {
	s, _ := newSvc(t)
	b, err := s.AddBinding(RoleModerator, UserSubject("mod"), AllScope)
	if err != nil {
		t.Fatal(err)
	}
	reloaded := make(chan struct{})
	removeWhileReadIsUnderWay(t, s, b.ID, func() { go func() { s.Reload(); close(reloaded) }() })
	<-reloaded
	if canKick(s, "mod") {
		t.Error("the removed binding grants again after a Reload")
	}
}
