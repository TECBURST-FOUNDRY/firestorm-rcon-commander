// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package rbac

import "testing"

// A stored value that is broken is not an empty one: nobody loses the duty to have two factors, and the other roles
// stay in the list when one is switched.
func TestBrokenTwoFactorListIsNotAnEmptyOne(t *testing.T) {
	s, _ := newSvc(t)
	if err := s.db.SetSetting(keyBuiltin2FA, `["admin"`); err != nil {
		t.Fatal(err)
	}
	if err := s.load(); err == nil {
		t.Error("loaded: no built-in role requires two factors now")
	}
	if err := s.SetRequireTwoFactor(nil, RoleViewer, true); err == nil {
		t.Error("the list was replaced by one with this role alone")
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
