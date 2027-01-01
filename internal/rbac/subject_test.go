// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package rbac

import (
	"strings"
	"testing"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

func TestValidGroupSubject(t *testing.T) {
	for _, ok := range []string{"group:keycloak:mods", "group:kc:a:b c", "group:ab:/admins", "discord:800000000000001:900000000000002"} {
		if !ValidGroupSubject(ok) {
			t.Errorf("%q refused", ok)
		}
	}
	for _, bad := range []string{"", "user:u_1", "token:3", "group:keycloak:", "group:local:x", "group:Key:x", "group:k:", "group:kc: x", "group:kc:a\x00", "group:kc:a\u200bb",
		"discord:1:2", "discord:80000000000a:900000000000002", "discord:800000000000001:", "group:kc:" + strings.Repeat("é", 70)} {
		if ValidGroupSubject(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
}

func groupEnv(t *testing.T, holders map[string][]string) *Service {
	t.Helper()
	db, err := storetest.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	s, err := New(db)
	if err != nil {
		t.Fatal(err)
	}
	s.Servers = func() []ServerRef {
		return []ServerRef{{ID: "a", Tags: []string{"eu"}}, {ID: "b", Tags: []string{"us"}}}
	}
	s.Groups = func(user string) []string {
		var out []string
		for g, us := range holders {
			for _, u := range us {
				if u == user {
					out = append(out, g)
				}
			}
		}
		return out
	}
	s.Holders = func(g string) []string { return holders[g] }
	return s
}

func TestGroupBindingsApplyToHolders(t *testing.T) {
	s := groupEnv(t, map[string][]string{"group:kc:mods": {"u1"}})
	if _, err := s.AddBinding(RoleModerator, "group:kc:mods", Scope{Kind: ScopeTags, Tags: []string{"eu"}}); err != nil {
		t.Fatal(err)
	}
	if !s.Principal("u1", "").Can(PlayersKick, "a", []string{"eu"}) || s.Principal("u1", "").Can(PlayersKick, "b", []string{"us"}) {
		t.Fatal("the group's binding does not apply to its holder (or applies beyond its scope)")
	}
	if s.Principal("u2", "").Can(PlayersKick, "a", []string{"eu"}) {
		t.Fatal("a non-holder got the group's grant")
	}
	if got := s.TagScopedUsers(); len(got) != 1 || got[0] != "u1" {
		t.Fatalf("tag-scoped users: %v", got)
	}
}

func TestGroupBindingChangeEndsHoldersSessions(t *testing.T) {
	s := groupEnv(t, map[string][]string{"group:kc:mods": {"u1", "u2"}})
	var ended, grew []string
	s.OnChange = func(u []string) { ended = append(ended, u...) }
	s.OnGrow = func(u []string) error { grew = append(grew, u...); return nil }
	b, err := s.AddBinding(RoleViewer, "group:kc:mods", AllScope)
	if err != nil {
		t.Fatal(err)
	}
	if len(ended) != 2 || len(grew) != 2 {
		t.Fatalf("add: ended %v grew %v", ended, grew)
	}
	ended = nil
	if err := s.RemoveBinding(b.ID); err != nil || len(ended) != 2 {
		t.Fatalf("remove: %v %v", err, ended)
	}
}

func TestSuperAdminNeverBindsToAGroup(t *testing.T) {
	s := groupEnv(t, nil)
	if _, err := s.AddBinding(RoleSuperAdmin, "group:kc:root", AllScope); err == nil {
		t.Fatal("Super admin bound to a group")
	}
	if _, err := s.AddBinding(RoleViewer, "group:KC:bad", AllScope); err == nil {
		t.Fatal("malformed group subject stored")
	}
	if _, err := s.AddBinding(RoleViewer, "discord:1:2", AllScope); err == nil {
		t.Fatal("malformed discord subject stored")
	}
}

func TestMayManageCountsInheritedGrants(t *testing.T) {
	s := groupEnv(t, map[string][]string{"group:kc:admins": {"boss"}})
	s.AddBinding(RoleAdmin, "group:kc:admins", AllScope)
	weak := NewPrincipal("m", "m", []Binding{{RoleID: RoleModerator, Subject: "user:m", Scope: AllScope}}, s.Role)
	if s.MayManage(weak, "boss") {
		t.Fatal("a moderator may manage an account that is Admin through a group")
	}
	if !s.MayManage(weak, "nobody") {
		t.Fatal("an account without grants cannot be managed")
	}
}

func TestLockoutOfAnActorWhoseRBACManageComesFromAGroup(t *testing.T) {
	s := groupEnv(t, map[string][]string{"group:kc:rbac": {"actor"}})
	rl, err := s.CreateRole(nil, "Binder", []Perm{RBACManage})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := s.AddBinding(rl.ID, "group:kc:rbac", AllScope)
	actor := s.Principal("actor", "actor")
	if !actor.Can(RBACManage, "", nil) {
		t.Fatal("setup")
	}
	if err := s.RemoveBindingBy(actor, b.ID); err != ErrLockout {
		t.Fatalf("an actor removed the group binding that gives it rbac.manage: %v", err)
	}
}

func TestLockoutIgnoresGroupDerivedSuperAdmins(t *testing.T) {
	// Super admin cannot be bound to a group at all, so a group can never be the last one that counts
	s := groupEnv(t, nil)
	s.Active = func(string) bool { return true }
	s.AddBinding(RoleSuperAdmin, "user:u1", AllScope)
	if s.SuperAdmins() != 1 {
		t.Fatal(s.SuperAdmins())
	}
	if !lose(s.WouldLoseSuperAdminIf(func(id string) (bool, error) { return id == "u1", nil })) {
		t.Fatal("losing the only Super admin must be reported")
	}
}
