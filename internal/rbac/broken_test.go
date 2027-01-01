// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package rbac

import (
	"bytes"
	"log"
	"os"
	"strings"
	"testing"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

// A list of the roles that require two factors that cannot be read does not stop the start and frees nobody from the
// duty: every built-in role has it until a switch, in either direction, writes the list anew.
func TestBrokenTwoFactorListMeansEveryBuiltInRole(t *testing.T) {
	for i, on := range []bool{false, true, false, false} {
		old, _ := newSvc(t)
		if err := old.db.SetSetting(keyBuiltin2FA, []string{`["admin"`, `["admin"`, "", "null"}[i]); err != nil {
			t.Fatal(err)
		}
		s, err := New(old.db)
		if err != nil {
			t.Fatalf("the program does not start: %v", err)
		}
		requires := func(s *Service) (n int) {
			for _, r := range s.Roles() {
				if r.RequireTwoFactor {
					n++
				}
			}
			return n
		}
		if n := requires(s); n != 4 {
			t.Fatalf("%d built-in roles require two factors, want all 4", n)
		}
		if err := s.SetRequireTwoFactor(nil, RoleViewer, on); err != nil {
			t.Fatal(err)
		}
		if _, broken, err := s.builtin2FA(); broken != nil || err != nil {
			t.Fatalf("switched to %v, the list is still broken: %v %v", on, broken, err)
		}
		again, err := New(s.db)
		if err != nil {
			t.Fatal(err)
		}
		if r, _ := again.Role(RoleViewer); r.RequireTwoFactor != on || requires(again) != map[bool]int{true: 4, false: 3}[on] {
			t.Errorf("after switching the viewer to %v: viewer %v, %d roles", on, r.RequireTwoFactor, requires(again))
		}
	}
}

// A database that does not answer is no broken value: the roles are not known, and New says so.
func TestTwoFactorListThatCannotBeAskedForIsAnError(t *testing.T) {
	s, _ := newSvc(t)
	storetest.FailTable(t, s.db, "settings")
	if _, err := New(s.db); err == nil {
		t.Error("New took no answer for a list")
	}
}

// Only the broken binding is reported, not those read after it.
func TestBrokenBindingIsReportedAlone(t *testing.T) {
	s, _ := newSvc(t)
	for _, u := range []string{"a", "b", "c"} {
		if _, err := s.AddBinding(RoleViewer, UserSubject(u), AllScope); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.db.DB.Exec(`UPDATE bindings SET scope_kind='servers', scope_values='["eu1"' WHERE subject='user:a'`); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	log.SetOutput(&out)
	defer log.SetOutput(os.Stderr)
	if err := s.load(); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(out.String(), "applies nowhere"); n != 1 {
		t.Errorf("%d bindings are reported as broken, want 1:\n%s", n, out.String())
	}
}

// A broken scope or permission list gives nothing, and the rest of the access rules work.
func TestBrokenBindingAndRoleGrantNothing(t *testing.T) {
	s, _ := newSvc(t)
	r, err := s.CreateRole(nil, "Broken", []Perm{PlayersKick, ServersView})
	if err != nil {
		t.Fatal(err)
	}
	for user, role := range map[string]string{"scope": RoleAdmin, "ok": RoleAdmin} {
		if _, err := s.AddBinding(role, UserSubject(user), Scope{Kind: ScopeServers, Servers: []string{"eu1"}}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.AddBinding(r.ID, UserSubject("role"), AllScope); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`UPDATE bindings SET scope_values='["eu1", 7]' WHERE subject='user:scope'`,
		`UPDATE roles SET permissions='["players.kick", 7]' WHERE name='Broken'`,
	} {
		if _, err := s.db.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.load(); err != nil {
		t.Fatal(err)
	}
	for user, want := range map[string]bool{"scope": false, "role": false, "ok": true} {
		if got := s.Principal(user, user).Can(PlayersKick, "eu1", []string{"eu"}); got != want {
			t.Errorf("%s may kick: %v, want %v", user, got, want)
		}
	}
}
