// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package rbac

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

func canKick(s *Service, user string) bool {
	return s.Can(s.Principal(user, user), PlayersKick, "eu1")
}

func eventually(t *testing.T, what string, f func() bool) {
	t.Helper()
	for i := 0; i < 300; i++ {
		if f() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timeout: %s", what)
}

// S8: a removal whose outcome is unknown (the database did not answer) is treated as removed at once; the snapshot
// is stale, writes that could grant wait, and the loop reads again until the truth is back.
func TestRemovalWithUnknownOutcomeIsTreatedAsRemovedAndReadAgain(t *testing.T) {
	s, _ := newSvc(t)
	b, err := s.AddBinding(RoleModerator, UserSubject("mod"), AllScope)
	if err != nil {
		t.Fatal(err)
	}
	if !canKick(s, "mod") {
		t.Fatal("setup")
	}
	storetest.FailNth(t, s.db, 1, func(q string) bool { return strings.Contains(q, "DELETE FROM bindings") })
	if err := s.RemoveBinding(b.ID); err == nil {
		t.Fatal("no error although the database failed")
	}
	if canKick(s, "mod") {
		t.Fatal("a removal with an unknown outcome still grants")
	}
	if !s.Stale() {
		t.Fatal("not marked stale")
	}
	if _, err := s.AddBinding(RoleViewer, UserSubject("other"), AllScope); !errors.Is(err, ErrStale) {
		t.Fatalf("a grant while the snapshot is stale: %v", err)
	}
	storetest.Heal(s.db)
	// the delete never happened: the read brings the binding back
	eventually(t, "fresh again", func() bool { return !s.Stale() })
	if !canKick(s, "mod") {
		t.Fatal("the binding that was never removed did not come back")
	}
	if _, err := s.AddBinding(RoleViewer, UserSubject("other"), AllScope); err != nil {
		t.Fatalf("writes after the snapshot is fresh: %v", err)
	}
}

// S8: the delete went through but the answer was lost; the retry finds no row. Memory must not keep the grant.
func TestRetryOfALostDeleteDropsTheBindingFromMemory(t *testing.T) {
	s, _ := newSvc(t)
	b, _ := s.AddBinding(RoleModerator, UserSubject("mod"), AllScope)
	if _, err := s.db.DB.Exec(`DELETE FROM bindings WHERE id=?`, b.ID); err != nil { // applied, the answer was lost
		t.Fatal(err)
	}
	if !canKick(s, "mod") {
		t.Fatal("setup: memory should still hold it")
	}
	if err := s.RemoveBinding(b.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("%v", err)
	}
	if canKick(s, "mod") {
		t.Fatal("the grant stays in memory after the retry")
	}
}

// S8: the insert went through, the re-read failed. The grant appears with the next successful read and the
// snapshot is stale until then.
func TestAddedBindingAppearsAfterAFailedReadIsRepeated(t *testing.T) {
	s, _ := newSvc(t)
	storetest.FailNth(t, s.db, 1, func(q string) bool { return strings.Contains(q, "SELECT id,role_id,subject") })
	if _, err := s.AddBinding(RoleModerator, UserSubject("mod"), AllScope); err == nil {
		t.Fatal("the failed re-read was not reported")
	}
	eventually(t, "read again", func() bool { return !s.Stale() })
	if !canKick(s, "mod") {
		t.Fatal("the binding is in the database but never reached memory")
	}
}

// S10: the owner of a token that cannot be looked up is an error, not "no owner" (which skipped the token like a
// service token and let a role editor change the two-factor rule for a stronger account).
func TestTokenOwnerLookupFailureRefusesTheTwoFactorChange(t *testing.T) {
	s, _ := newSvc(t)
	if _, err := s.AddBinding(RoleSuperAdmin, UserSubject("root"), AllScope); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddBinding(RoleModerator, TokenSubject("tok1"), AllScope); err != nil {
		t.Fatal(err)
	}
	boom := errors.New("database down")
	s.TokenOwner = func(string) (string, error) { return "", boom }
	root := s.Principal("root", "root")
	if err := s.SetRequireTwoFactor(root, RoleModerator, true); !errors.Is(err, boom) {
		t.Fatalf("a failed owner lookup: %v", err)
	}
	if r, _ := s.Role(RoleModerator); r.RequireTwoFactor {
		t.Fatal("the requirement was changed")
	}
	s.TokenOwner = func(string) (string, error) { return "", nil } // a service token: allowed
	if err := s.SetRequireTwoFactor(root, RoleModerator, true); err != nil {
		t.Fatal(err)
	}
}
