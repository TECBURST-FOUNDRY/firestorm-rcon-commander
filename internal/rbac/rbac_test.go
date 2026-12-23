// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package rbac

import (
	"testing"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

type fleet struct{ tags map[string][]string }

func (f *fleet) refs() []ServerRef {
	var out []ServerRef
	for id, t := range f.tags {
		out = append(out, ServerRef{ID: id, Tags: t})
	}
	return out
}

func newSvc(t *testing.T) (*Service, *fleet) {
	st, err := storetest.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	s, err := New(st)
	if err != nil {
		t.Fatal(err)
	}
	f := &fleet{tags: map[string][]string{"eu1": {"eu"}, "eu2": {"eu", "pvp"}, "us1": {"us"}}}
	s.Servers = f.refs
	return s, f
}

func TestEvaluation(t *testing.T) {
	s, f := newSvc(t)
	tagEU := Scope{Kind: ScopeTags, Tags: []string{"eu"}}
	mk := func(user, role string, sc Scope) { s.AddBinding(role, UserSubject(user), sc) }
	mk("mod", RoleModerator, tagEU)
	mk("srv", RoleAdmin, Scope{Kind: ScopeServers, Servers: []string{"us1"}})
	mk("root", RoleSuperAdmin, AllScope)
	mk("view", RoleViewer, AllScope)
	mk("idmod", RoleModerator, tagEU)
	mk("idmod", RoleAdmin, Scope{Kind: ScopeServers, Servers: []string{"eu1"}})
	cases := []struct {
		name   string
		user   string
		perm   Perm
		server string
		want   bool
	}{
		{"tag scope covers tagged server", "mod", PlayersKick, "eu1", true},
		{"tag scope covers second tag server", "mod", PlayersBan, "eu2", true},
		{"server outside scope denied", "mod", PlayersKick, "us1", false},
		{"unknown server denied", "mod", ServersView, "nope", false},
		{"moderator has no identifiers", "mod", PlayersViewIdentifiers, "eu1", false},
		{"moderator has no runtime", "mod", ServerRuntime, "eu1", false},
		{"server scope", "srv", ServerRuntime, "us1", true},
		{"server scope other server", "srv", ServerRuntime, "eu1", false},
		{"global-only through scoped admin binding denied", "srv", ServersTags, "us1", false},
		{"global-only update command through scoped binding denied", "srv", ServersUpdateCommand, "us1", false},
		{"global-only connection through tag binding denied", "mod", ServersConnection, "eu1", false},
		{"super admin global", "root", ServersTags, "", true},
		{"super admin rbac", "root", RBACManage, "", true},
		{"admin template is not global", "srv", UsersManage, "", false},
		{"viewer sees", "view", ServersView, "us1", true},
		{"viewer cannot kick", "view", PlayersKick, "us1", false},
		{"console needs identifiers (admin on eu1 has both)", "idmod", ConsoleRun, "eu1", true},
		{"console on eu2: moderator has neither", "idmod", ConsoleRun, "eu2", false},
		{"console for super admin", "root", ConsoleRun, "eu1", true},
		{"no bindings", "nobody", ServersView, "eu1", false},
	}
	for _, c := range cases {
		p := s.Principal(c.user, c.user)
		if got := s.Can(p, c.perm, c.server); got != c.want {
			t.Errorf("%s: Can(%s,%s)=%v want %v", c.name, c.perm, c.server, got, c.want)
		}
	}
	// tags are live: a tag removed from eu1 takes the moderator's access, a tag added to us1 gives it
	p := s.Principal("mod", "mod")
	f.tags["eu1"] = []string{"other"}
	if s.Can(p, PlayersKick, "eu1") {
		t.Error("tag removed: access must end")
	}
	f.tags["us1"] = []string{"us", "eu"}
	if !s.Can(p, PlayersKick, "us1") {
		t.Error("tag added: access must start")
	}
	if got := s.ServersWith(p, ServersView); len(got) != 2 {
		t.Errorf("visible servers: %v", got)
	}
}

func TestConsoleNeedsIdentifiersInCustomRole(t *testing.T) {
	s, _ := newSvc(t)
	if err := s.PutRole(Role{ID: "c", Name: "Console only", Perms: []Perm{ServersView, ConsoleRun}}); err != nil {
		t.Fatal(err)
	}
	s.AddBinding("c", UserSubject("u"), AllScope)
	if s.Can(s.Principal("u", "u"), ConsoleRun, "eu1") {
		t.Fatal("console.run without identifiers must be ineffective")
	}
	s.PutRole(Role{ID: "c", Name: "Console only", Perms: []Perm{ServersView, ConsoleRun, PlayersViewIdentifiers}})
	if !s.Can(s.Principal("u", "u"), ConsoleRun, "eu1") {
		t.Fatal("console.run with identifiers must work")
	}
}

func TestBindingValidationAndSuperAdminScope(t *testing.T) {
	s, _ := newSvc(t)
	if _, err := s.AddBinding(RoleSuperAdmin, "user:x", Scope{Kind: ScopeTags, Tags: []string{"eu"}}); err == nil {
		t.Fatal("super admin must only be bindable with scope all")
	}
	if _, err := s.AddBinding("nope", "user:x", AllScope); err == nil {
		t.Fatal("unknown role")
	}
	if _, err := s.AddBinding(RoleViewer, "user:x", Scope{Kind: ScopeTags}); err == nil {
		t.Fatal("empty tags scope")
	}
	if err := s.PutRole(Role{ID: RoleAdmin, Name: "x"}); err == nil {
		t.Fatal("built-in ids are reserved")
	}
	if err := s.PutRole(Role{ID: "r", Name: "r", Perms: []Perm{"bogus.perm"}}); err == nil {
		t.Fatal("unknown permission")
	}
}

func TestChangeCallbackAndTagScopedUsers(t *testing.T) {
	s, _ := newSvc(t)
	var got []string
	s.OnChange = func(ids []string) { got = append(got, ids...) }
	b, _ := s.AddBinding(RoleModerator, UserSubject("u1"), Scope{Kind: ScopeTags, Tags: []string{"eu"}})
	s.AddBinding(RoleModerator, UserSubject("u2"), AllScope)
	if users := s.TagScopedUsers(); len(users) != 1 || users[0] != "u1" {
		t.Fatalf("tag scoped %v", users)
	}
	s.RemoveBinding(b.ID)
	if len(got) != 3 || got[0] != "u1" {
		t.Fatalf("callbacks %v", got)
	}
	if s.Can(s.Principal("u1", "u1"), ServersView, "eu1") {
		t.Fatal("binding removed")
	}
}

func TestCatalogueMatchesSpec(t *testing.T) {
	want := map[Perm]bool{ // true = global-only
		ServersView: false, LogView: false, HistoryView: false, PlayersViewIdentifiers: false, PlayersKick: false,
		PlayersBan: false, PlayersMute: false, PlayersMessage: false, PlayersManage: false, ChatSend: false, ChatReview: false,
		MapManage: false, ConsoleRun: false, ServerRuntime: false, ServerUpdate: false, ServerSettings: false,
		BansView: false, BansLift: false, AuditView: false,
		ServersCreate: true, ServersDelete: true, ServersConnection: true, ServersUpdateCommand: true, ServersTags: true,
		UsersManage: true, RBACManage: true, AuthManage: true, SettingsManage: true, PlayersErase: true,
	}
	if len(Catalogue) != len(want) {
		t.Fatalf("catalogue has %d entries, spec %d", len(Catalogue), len(want))
	}
	for _, i := range Catalogue {
		if g, ok := want[i.Perm]; !ok || g != i.Global {
			t.Errorf("%s global=%v", i.Perm, i.Global)
		}
	}
	tpl := map[string]Role{}
	for _, r := range Templates() {
		tpl[r.ID] = r
	}
	if len(tpl[RoleViewer].Perms) != 4 || len(tpl[RoleModerator].Perms) != 10 {
		t.Fatalf("viewer %d moderator %d", len(tpl[RoleViewer].Perms), len(tpl[RoleModerator].Perms))
	}
	for _, p := range tpl[RoleAdmin].Perms {
		if IsGlobal(p) {
			t.Errorf("admin template holds global-only %s", p)
		}
	}
	if len(tpl[RoleSuperAdmin].Perms) != len(Catalogue) {
		t.Fatal("super admin has everything")
	}
}
