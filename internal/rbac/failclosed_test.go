// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package rbac

import (
	"errors"
	"sync"
	"testing"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

// A count of Super admins made of lookups that failed is not 0: it must not let the last one go.
func TestLockoutRuleStopsWhenTheCountCannotBeMade(t *testing.T) {
	s, root, mgr := rootSvc(t)
	var rootB Binding
	for _, b := range s.BindingsOf(UserSubject("root")) {
		rootB = b
	}
	boom := errors.New("database down")
	s.ActiveErr = func(string) (bool, error) { return false, boom }
	if err := s.RemoveBindingBy(mgr, rootB.ID); !errors.Is(err, boom) {
		t.Fatalf("removing the last Super admin with an unknown count: %v (want the database error, not success)", err)
	}
	if _, err := s.WouldLoseSuperAdmin("root"); !errors.Is(err, boom) {
		t.Fatalf("WouldLoseSuperAdmin: %v", err)
	}
	if _, err := s.WouldLoseSuperAdminIf(func(string) (bool, error) { return true, nil }); !errors.Is(err, boom) {
		t.Fatalf("WouldLoseSuperAdminIf: %v", err)
	}
	if len(s.BindingsOf(UserSubject("root"))) != 1 {
		t.Fatal("the binding went anyway")
	}
	_ = root
}

// The permission check reads memory: a database that fails does not turn a grant into a denial, and a denial never
// into a grant; the group lookup that fails gives no group grants (less, never more).
func TestPermissionCheckDoesNotNeedTheDatabase(t *testing.T) {
	s, _ := newSvc(t)
	s.AddBinding(RoleModerator, UserSubject("mod"), Scope{Kind: ScopeTags, Tags: []string{"eu"}})
	storetest.FailAll(t, s.db)
	p := s.Principal("mod", "mod")
	if !s.Can(p, PlayersKick, "eu1") {
		t.Error("a held permission was lost with the database")
	}
	if s.Can(p, PlayersKick, "us1") || s.Can(p, ServerRuntime, "eu1") {
		t.Error("a permission appeared with the database down")
	}
}

// A failed re-read after a removal does not leave the removed binding in memory.
func TestFailedReloadAfterARemovalCutsMemory(t *testing.T) {
	s, _ := newSvc(t)
	b, err := s.AddBinding(RoleAdmin, UserSubject("adm"), AllScope)
	if err != nil {
		t.Fatal(err)
	}
	// the DELETE goes through, the SELECT of the reload does not
	storetest.Fail(t, s.db, func(q string) bool { return len(q) > 6 && q[:6] == "SELECT" })
	if err := s.RemoveBinding(b.ID); err == nil {
		// the lookup of the subject before the delete is a SELECT too: it fails first, nothing is removed
		t.Fatal("expected the failing lookup to stop the removal")
	}
	storetest.Heal(s.db)
	if err := s.RemoveBinding(b.ID); err != nil {
		t.Fatal(err)
	}
	b2, _ := s.AddBinding(RoleAdmin, UserSubject("adm2"), AllScope)
	storetest.Fail(t, s.db, func(q string) bool {
		return q == `SELECT id,role_id,subject,scope_kind,scope_values,managed_by FROM bindings ORDER BY id`
	})
	if err := s.RemoveBinding(b2.ID); err == nil {
		t.Fatal("the failed reload was not reported")
	}
	if len(s.BindingsOf(UserSubject("adm2"))) != 0 {
		t.Fatal("a removed binding is still granted in memory")
	}
}

// Two changes that would each remove one of the last two Super admins never both succeed.
func TestTwoRemovalsOfTheLastTwoSuperAdminsNeverBothSucceed(t *testing.T) {
	for round := 0; round < 5; round++ {
		s, root, _ := rootSvc(t)
		b2, _ := s.AddBinding(RoleSuperAdmin, UserSubject("second"), AllScope)
		var b1 Binding
		for _, b := range s.BindingsOf(UserSubject("root")) {
			b1 = b
		}
		var wg sync.WaitGroup
		res := make([]error, 2)
		start := make(chan struct{})
		for i, id := range []int64{b1.ID, b2.ID} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				res[i] = s.RemoveBindingBy(root, id)
			}()
		}
		close(start)
		wg.Wait()
		if res[0] == nil && res[1] == nil {
			t.Fatalf("round %d: both removals succeeded, no Super admin is left", round)
		}
		if n := s.SuperAdmins(); n != 1 {
			t.Fatalf("round %d: %d Super admins left", round, n)
		}
	}
}
