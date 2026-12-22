// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package rbac

import (
	"errors"
	"testing"
)

// otherProcess is a second service on the database of s: the command line, or a second commander (its own memory, it
// writes behind the back of s).
func otherProcess(t *testing.T, s *Service) *Service {
	t.Helper()
	o, err := New(s.db)
	if err != nil {
		t.Fatal(err)
	}
	return o
}

// Round 3, point 6: UpdateRole judges the holders of the role as the database has them, not as this process last
// read them. Another process bound the role to a group after this one loaded it.
func TestUpdateRoleSeesABindingAnotherProcessMade(t *testing.T) {
	s, _ := newSvc(t)
	role, err := s.CreateRole(nil, "Ops", []Perm{ServersView})
	if err != nil {
		t.Fatal(err)
	}
	other := otherProcess(t, s)
	if _, err := other.AddBinding(role.ID, GroupSubject("keycloak", "ops"), AllScope); err != nil {
		t.Fatal(err)
	}
	super, _ := s.Role(RoleSuperAdmin)
	// a role bound to a group never holds every Super admin permission (the group's members are not vetted)
	if err := s.UpdateRole(nil, role.ID, nil, super.Perms); !errors.Is(err, ErrGroupSuperAdmin) {
		t.Fatalf("a role another process bound to a group became a Super admin: %v", err)
	}
	if r, _ := s.Role(role.ID); len(r.Perms) != 1 {
		t.Fatalf("the permissions changed: %v", r.Perms)
	}
}

// Round 3, point 6: SetRequireTwoFactor counts the holders the database has: another process bound the role to a
// Super admin, whom an actor who is not a direct Super admin may not change the requirement for.
func TestSetRequireTwoFactorSeesABindingAnotherProcessMade(t *testing.T) {
	s, _ := newSvc(t)
	if _, err := s.AddBinding(RoleSuperAdmin, UserSubject("root"), AllScope); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddBinding(RoleAdmin, UserSubject("mgr"), AllScope); err != nil {
		t.Fatal(err)
	}
	role, err := s.CreateRole(nil, "Ops", []Perm{ServersView})
	if err != nil {
		t.Fatal(err)
	}
	other := otherProcess(t, s)
	if _, err := other.AddBinding(role.ID, UserSubject("root"), AllScope); err != nil {
		t.Fatal(err)
	}
	mgr := s.Principal("mgr", "mgr")
	if err := s.SetRequireTwoFactor(mgr, role.ID, true); !errors.Is(err, ErrEscalation) {
		t.Fatalf("a role another process bound to a Super admin: %v", err)
	}
	if r, _ := s.Role(role.ID); r.RequireTwoFactor {
		t.Fatal("the requirement was switched on")
	}
	// the direct Super admin may
	if err := s.SetRequireTwoFactor(s.Principal("root", "root"), role.ID, true); err != nil {
		t.Fatal(err)
	}
}
