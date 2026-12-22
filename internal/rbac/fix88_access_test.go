// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package rbac

import (
	"errors"
	"testing"
)

// Item 7: two group-bound roles that together hold every permission do not manage a direct Super admin (or any
// direct binding); a direct Super admin manages everyone, itself included.
func TestMayManageJudgesDirectBindingsWithDirectGrantsOnly(t *testing.T) {
	s := groupEnv(t, map[string][]string{"group:kc:ops": {"member"}})
	var all []Perm
	for _, c := range Catalogue {
		all = append(all, c.Perm)
	}
	a, err := s.CreateRole(nil, "Nearly", all[:len(all)-1])
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.CreateRole(nil, "Rest", all[len(all)-1:])
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range []Role{a, b} {
		if _, err := s.AddBinding(r.ID, "group:kc:ops", AllScope); err != nil {
			t.Fatal(err)
		}
	}
	s.AddBinding(RoleSuperAdmin, UserSubject("owner"), AllScope)
	s.AddBinding(RoleModerator, UserSubject("lena"), AllScope)
	member, owner := s.Principal("member", "member"), s.Principal("owner", "owner")
	if !member.Can(RBACManage, "", nil) || !member.Can(UsersManage, "", nil) {
		t.Fatal("setup: the group holds no rights")
	}
	if s.MayManage(member, "owner") || s.MayManage(member, "lena") {
		t.Fatal("rights from a group manage an account that holds direct bindings")
	}
	if !s.MayManage(owner, "owner") || !s.MayManage(owner, "lena") || !s.MayManage(member, "nobody-with-bindings") {
		t.Fatal("a direct Super admin manages everyone, itself included; anyone manages an account without bindings")
	}
}

// Round 2, point 2: removing a binding uses the ceiling of making it: group rights do not remove a direct binding,
// a direct Super admin removes anything but the last way in.
func TestRemoveBindingByUsesTheCeilingOfMakingIt(t *testing.T) {
	s := groupEnv(t, map[string][]string{"group:kc:ops": {"member"}})
	var all []Perm
	for _, c := range Catalogue {
		all = append(all, c.Perm)
	}
	a, _ := s.CreateRole(nil, "Nearly", all[:len(all)-1])
	b, _ := s.CreateRole(nil, "Rest", all[len(all)-1:])
	for _, r := range []Role{a, b} {
		if _, err := s.AddBinding(r.ID, "group:kc:ops", AllScope); err != nil {
			t.Fatal(err)
		}
	}
	s.AddBinding(RoleSuperAdmin, UserSubject("owner"), AllScope)
	s.AddBinding(RoleSuperAdmin, UserSubject("second"), AllScope)
	direct, err := s.AddBinding(RoleModerator, UserSubject("lena"), AllScope)
	if err != nil {
		t.Fatal(err)
	}
	member, owner := s.Principal("member", "member"), s.Principal("owner", "owner")
	if err := s.RemoveBindingBy(member, direct.ID); !errors.Is(err, ErrEscalation) {
		t.Fatalf("group rights removed a direct binding: %v", err)
	}
	if s.MayManage(member, "lena") {
		t.Fatal("the account is manageable by group rights")
	}
	if err := s.RemoveBindingBy(owner, direct.ID); err != nil {
		t.Fatalf("a direct Super admin: %v", err)
	}
}
