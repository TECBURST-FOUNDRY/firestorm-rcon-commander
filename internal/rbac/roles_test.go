// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package rbac

import (
	"errors"
	"sync"
	"testing"
)

// rootSvc has a Super admin "root" (active) and a restricted "mgr" with a custom
// role that holds rbac.manage and users.manage only.
func rootSvc(t *testing.T) (*Service, *Principal, *Principal) {
	s, _ := newSvc(t)
	s.AddBinding(RoleSuperAdmin, UserSubject("root"), AllScope)
	root := s.Principal("root", "root")
	if err := s.PutRole(Role{ID: "r_mgr", Name: "Manager", Perms: []Perm{RBACManage, UsersManage}}); err != nil {
		t.Fatal(err)
	}
	s.AddBinding("r_mgr", UserSubject("mgr"), AllScope)
	return s, root, s.Principal("mgr", "mgr")
}

func TestCreateUpdateDeleteRole(t *testing.T) {
	s, root, _ := rootSvc(t)
	r, err := s.CreateRole(root, "Night mod", []Perm{ServersView, PlayersKick, PlayersKick})
	if err != nil || r.ID == "" || len(r.Perms) != 2 || r.Builtin {
		t.Fatalf("create: %v %+v", err, r)
	}
	if _, err := s.CreateRole(root, "night MOD", []Perm{ServersView}); !errors.Is(err, ErrNameTaken) {
		t.Fatalf("duplicate name: %v", err)
	}
	if _, err := s.CreateRole(root, "viewer", []Perm{ServersView}); !errors.Is(err, ErrNameTaken) {
		t.Fatalf("name of a template: %v", err)
	}
	if _, err := s.CreateRole(root, "  ", nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty name: %v", err)
	}
	if _, err := s.CreateRole(root, "Bad", []Perm{"nope.nothing"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unknown perm: %v", err)
	}
	if _, err := s.CreateRole(root, "Console", []Perm{ConsoleRun}); !errors.Is(err, ErrDependency) {
		t.Fatalf("console.run without identifiers: %v", err)
	}
	if _, err := s.CreateRole(root, "Console ok", []Perm{ConsoleRun, PlayersViewIdentifiers}); err != nil {
		t.Fatal(err)
	}
	name := "Day mod"
	if err := s.UpdateRole(root, r.ID, &name, []Perm{ServersView, LogView}); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Role(r.ID); got.Name != "Day mod" || len(got.Perms) != 2 || got.Perms[0] != LogView {
		t.Fatalf("update: %+v", got)
	}
	for _, id := range []string{RoleViewer, RoleSuperAdmin} {
		if err := s.UpdateRole(root, id, &name, nil); !errors.Is(err, ErrBuiltin) {
			t.Fatalf("edit %s: %v", id, err)
		}
		if err := s.DeleteRole(root, id); !errors.Is(err, ErrBuiltin) {
			t.Fatalf("delete %s: %v", id, err)
		}
	}
	// bound: refused with the bindings listed
	b, _ := s.AddBinding(r.ID, UserSubject("x"), tagScope("eu"))
	var in *InUseError
	if err := s.DeleteRole(root, r.ID); !errors.As(err, &in) || len(in.Bindings) != 1 || in.Bindings[0].ID != b.ID {
		t.Fatalf("delete while bound: %v", err)
	}
	s.RemoveBinding(b.ID)
	if err := s.DeleteRole(root, r.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Role(r.ID); ok {
		t.Fatal("role still there")
	}
	if err := s.DeleteRole(root, r.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second delete: %v", err)
	}
}

func TestRoleEditorCannotGrantWhatItDoesNotHold(t *testing.T) {
	s, _, mgr := rootSvc(t)
	if _, err := s.CreateRole(mgr, "Sneaky", []Perm{ServerRuntime}); !errors.Is(err, ErrEscalation) {
		t.Fatalf("create with a permission the actor lacks: %v", err)
	}
	r, err := s.CreateRole(mgr, "Harmless", []Perm{UsersManage})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateRole(mgr, r.ID, nil, []Perm{UsersManage, ServersDelete}); !errors.Is(err, ErrEscalation) {
		t.Fatalf("adding a global permission the actor lacks: %v", err)
	}
	// binding Super admin to oneself
	if _, err := s.AddBindingBy(mgr, RoleSuperAdmin, UserSubject("mgr"), AllScope); !errors.Is(err, ErrEscalation) {
		t.Fatalf("self-made Super admin: %v", err)
	}
	if _, err := s.AddBindingBy(mgr, RoleAdmin, UserSubject("mgr"), AllScope); !errors.Is(err, ErrEscalation) {
		t.Fatalf("self-made Admin: %v", err)
	}
	if _, err := s.AddBindingBy(mgr, r.ID, UserSubject("other"), AllScope); err != nil {
		t.Fatalf("a role within the actor's own permissions: %v", err)
	}
}

func TestBindingCeilingForScopes(t *testing.T) {
	s, root, _ := rootSvc(t)
	// scoped actor with rbac.manage is not possible (global), so test the ceiling with a principal built from a tag-scoped admin plus rbac
	s.PutRole(Role{ID: "r_eu", Name: "EU admin", Perms: append(scopable(), RBACManage)})
	s.AddBinding("r_eu", UserSubject("eu"), tagScope("eu"))
	eu := s.Principal("eu", "eu")
	if _, err := s.AddBindingBy(eu, RoleModerator, UserSubject("t"), tagScope("eu")); err != nil {
		t.Fatalf("within its own tag: %v", err)
	}
	if _, err := s.AddBindingBy(eu, RoleModerator, UserSubject("t"), tagScope("us")); !errors.Is(err, ErrEscalation) {
		t.Fatalf("another tag: %v", err)
	}
	if _, err := s.AddBindingBy(eu, RoleModerator, UserSubject("t"), AllScope); !errors.Is(err, ErrEscalation) {
		t.Fatalf("all servers: %v", err)
	}
	if _, err := s.AddBindingBy(eu, RoleModerator, UserSubject("t"), tagScope("nobody-has-this")); !errors.Is(err, ErrEscalation) {
		t.Fatalf("an empty tag would widen later: %v", err)
	}
	_ = root
}

func TestLockoutOfTheLastSuperAdmin(t *testing.T) {
	s, root, mgr := rootSvc(t)
	var rootB Binding
	for _, b := range s.BindingsOf(UserSubject("root")) {
		rootB = b
	}
	if err := s.RemoveBindingBy(mgr, rootB.ID); !errors.Is(err, ErrLockout) {
		t.Fatalf("removing the last Super admin binding: %v", err)
	}
	if !lose(s.WouldLoseSuperAdmin("root")) {
		t.Fatal("disabling or deleting the last Super admin must be refused")
	}
	b2, _ := s.AddBinding(RoleSuperAdmin, UserSubject("second"), AllScope)
	if lose(s.WouldLoseSuperAdmin("root")) {
		t.Fatal("a second Super admin exists")
	}
	// an inactive second one does not count
	s.Active = func(id string) bool { return id != "second" }
	if !lose(s.WouldLoseSuperAdmin("root")) {
		t.Fatal("a disabled Super admin does not count")
	}
	s.Active = nil
	if err := s.RemoveBindingBy(root, b2.ID); err != nil {
		t.Fatalf("with two, removing one is fine: %v", err)
	}
}

func TestOwnLastRBACManageStays(t *testing.T) {
	s, _, mgr := rootSvc(t)
	var mgrB Binding
	for _, b := range s.BindingsOf(UserSubject("mgr")) {
		mgrB = b
	}
	if err := s.RemoveBindingBy(mgr, mgrB.ID); !errors.Is(err, ErrLockout) {
		t.Fatalf("removing own last rbac.manage: %v", err)
	}
	if err := s.UpdateRole(mgr, "r_mgr", nil, []Perm{UsersManage}); !errors.Is(err, ErrLockout) {
		t.Fatalf("editing own role to drop rbac.manage: %v", err)
	}
	// a second source of rbac.manage makes the removal fine
	s.AddBinding(RoleSuperAdmin, UserSubject("mgr"), AllScope)
	mgr = s.Principal("mgr", "mgr")
	if err := s.RemoveBindingBy(mgr, mgrB.ID); err != nil {
		t.Fatalf("second source: %v", err)
	}
}

func TestParallelRemovalsKeepOneSuperAdmin(t *testing.T) {
	s, _, _ := rootSvc(t)
	a, _ := s.AddBinding(RoleSuperAdmin, UserSubject("a"), AllScope)
	for _, b := range s.BindingsOf(UserSubject("root")) {
		var wg sync.WaitGroup
		var mu sync.Mutex
		ok := 0
		for _, id := range []int64{a.ID, b.ID} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if s.RemoveBindingBy(s.Principal("root", "root"), id) == nil {
					mu.Lock()
					ok++
					mu.Unlock()
				}
			}()
		}
		wg.Wait()
		if ok != 1 {
			t.Fatalf("%d removals succeeded", ok)
		}
	}
}

func TestExplain(t *testing.T) {
	s, f := newSvc(t)
	mod, _ := s.AddBinding(RoleModerator, UserSubject("u"), tagScope("eu"))
	view, _ := s.AddBinding(RoleViewer, UserSubject("u"), Scope{Kind: ScopeServers, Servers: []string{"eu1"}})
	s.AddBinding(RoleAdmin, UserSubject("u"), Scope{Kind: ScopeServers, Servers: []string{"us1"}})
	p := s.Principal("u", "u")
	d := s.Explain(p, PlayersKick, "eu1")
	if !d.Allowed || len(d.Via) != 1 || d.Via[0].BindingID != mod.ID || d.Via[0].RoleID != RoleModerator {
		t.Fatalf("kick on eu1: %+v", d)
	}
	d = s.Explain(p, ServersView, "eu1")
	if !d.Allowed || len(d.Via) != 2 {
		t.Fatalf("both bindings decide: %+v", d)
	}
	_ = view
	if d = s.Explain(p, PlayersKick, "us1"); !d.Allowed || d.Via[0].RoleID != RoleAdmin {
		t.Fatalf("admin on us1: %+v", d)
	}
	if d = s.Explain(p, ServerRuntime, "eu1"); d.Allowed || d.Reason != ReasonOutsideScope {
		t.Fatalf("runtime on eu1 (only the admin binding on us1 has it): %+v", d)
	}
	if d = s.Explain(p, ServerRuntime, "us1"); !d.Allowed {
		t.Fatalf("runtime on us1: %+v", d)
	}
	if d = s.Explain(p, UsersManage, ""); d.Allowed || d.Reason != ReasonNoGrant {
		t.Fatalf("global perm no grant: %+v", d)
	}
	if d = s.Explain(p, PlayersKick, "nope"); d.Allowed || d.Reason != ReasonUnknownServer {
		t.Fatalf("unknown server: %+v", d)
	}
	// a global permission held only through a scoped binding
	s.PutRole(Role{ID: "r_g", Name: "G", Perms: []Perm{RBACManage}})
	s.AddBinding("r_g", UserSubject("v"), tagScope("eu"))
	if d = s.Explain(s.Principal("v", "v"), RBACManage, ""); d.Allowed || d.Reason != ReasonGlobalNeedsAll {
		t.Fatalf("global via tag scope: %+v", d)
	}
	// console.run without identifiers
	s.PutRole(Role{ID: "r_c", Name: "C", Perms: []Perm{ConsoleRun, ServersView}})
	s.AddBinding("r_c", UserSubject("w"), AllScope)
	if d = s.Explain(s.Principal("w", "w"), ConsoleRun, "eu1"); d.Allowed || d.Reason != ReasonNeedsIdentifiers {
		t.Fatalf("console without identifiers: %+v", d)
	}
	f.tags["eu1"] = []string{"us"}
	if d = s.Explain(p, PlayersKick, "eu1"); d.Allowed {
		t.Fatalf("tag moved away, binding by tag must no longer decide: %+v", d)
	}
}

func TestBindingStatus(t *testing.T) {
	s, _ := newSvc(t)
	all, _ := s.AddBinding(RoleViewer, UserSubject("u"), AllScope)
	ok, _ := s.AddBinding(RoleViewer, UserSubject("u"), tagScope("eu"))
	dead, _ := s.AddBinding(RoleViewer, UserSubject("u"), Scope{Kind: ScopeServers, Servers: []string{"gone"}})
	mixed, _ := s.AddBinding(RoleViewer, UserSubject("u"), Scope{Kind: ScopeServers, Servers: []string{"eu1", "gone"}})
	notag, _ := s.AddBinding(RoleViewer, UserSubject("u"), tagScope("ghost"))
	if st := s.Status(all); st.AppliesTo != 3 || st.Inert {
		t.Fatalf("all: %+v", st)
	}
	if st := s.Status(ok); st.AppliesTo != 2 || st.Inert || len(st.Unknown) != 0 {
		t.Fatalf("tag eu: %+v", st)
	}
	if st := s.Status(dead); st.AppliesTo != 0 || !st.Inert || len(st.Unknown) != 1 || st.Unknown[0] != "gone" {
		t.Fatalf("dead: %+v", st)
	}
	if st := s.Status(mixed); st.AppliesTo != 1 || st.Inert || len(st.Unknown) != 1 {
		t.Fatalf("mixed: %+v", st)
	}
	if st := s.Status(notag); !st.Inert || st.Unknown[0] != "ghost" {
		t.Fatalf("unknown tag: %+v", st)
	}
	if n := s.Preview(tagScope("eu", "us")); n != 3 {
		t.Fatalf("preview: %d", n)
	}
}

func TestRemoveSubjectAndReload(t *testing.T) {
	s, _ := newSvc(t)
	s.AddBinding(RoleViewer, UserSubject("u"), AllScope)
	s.AddBinding(RoleViewer, UserSubject("v"), AllScope)
	var changed []string
	s.OnChange = func(u []string) { changed = u }
	if err := s.RemoveSubject(UserSubject("u")); err != nil {
		t.Fatal(err)
	}
	if len(s.BindingsOf(UserSubject("u"))) != 0 || len(s.BindingsOf(UserSubject("v"))) != 1 || len(changed) != 1 || changed[0] != "u" {
		t.Fatalf("remove subject: %v", changed)
	}
}

func tagScope(tags ...string) Scope { return Scope{Kind: ScopeTags, Tags: tags} }

func TestManagingAUserNeedsTheirPermissions(t *testing.T) {
	s, root, mgr := rootSvc(t)
	s.AddBinding(RoleModerator, UserSubject("lowly"), tagScope("eu"))
	// mgr holds no scopable permission: it may not manage a moderator, nor a Super admin
	if s.MayManage(mgr, "lowly") || s.MayManage(mgr, "root") {
		t.Fatal("a manager without the target's permissions took over an account")
	}
	if !s.MayManage(root, "lowly") || !s.MayManage(root, "root") || !s.MayManage(mgr, "nobody-with-bindings") {
		t.Fatal("root manages everyone; anyone manages a user without bindings")
	}
	var b Binding
	for _, x := range s.BindingsOf(UserSubject("lowly")) {
		b = x
	}
	if err := s.RemoveBindingBy(mgr, b.ID); !errors.Is(err, ErrEscalation) {
		t.Fatalf("removing a binding the actor could not grant: %v", err)
	}
	if err := s.RemoveBindingBy(root, b.ID); err != nil {
		t.Fatal(err)
	}
}

func TestCheckBinding(t *testing.T) {
	s, root, _ := rootSvc(t)
	for _, c := range []struct {
		role string
		sc   Scope
		want error
	}{
		{RoleModerator, tagScope("eu"), nil},
		{RoleSuperAdmin, tagScope("eu"), ErrInvalid},
		{"nope", AllScope, ErrInvalid},
		{RoleViewer, Scope{Kind: ScopeServers}, ErrInvalid},
		{RoleViewer, Scope{Kind: "x"}, ErrInvalid},
	} {
		if err := s.CheckBinding(root, UserSubject("t"), c.role, c.sc); !errors.Is(err, c.want) && !(err == nil && c.want == nil) {
			t.Errorf("%s %+v: %v, want %v", c.role, c.sc, err, c.want)
		}
	}
}

// I4b: what a group gives never authorises a direct binding, and Super admin needs a direct Super admin binding.
func TestDirectBindingsCountDirectGrantsOnly(t *testing.T) {
	s, _ := newSvc(t)
	global := []Perm{}
	for _, c := range Catalogue {
		if c.Global {
			global = append(global, c.Perm)
		}
	}
	plat, err := s.CreateRole(nil, "Platform", global)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddBinding(RoleAdmin, "group:kc:ops", AllScope); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddBinding(plat.ID, "group:kc:owners", AllScope); err != nil {
		t.Fatal(err)
	}
	s.Groups = func(string) []string { return []string{"group:kc:ops", "group:kc:owners"} }
	mal := s.Principal("mal", "mal")
	if err := s.CheckBinding(mal, UserSubject("mal"), RoleSuperAdmin, AllScope); err == nil {
		t.Fatal("split group roles minted a direct Super admin")
	}
	if err := s.CheckBinding(mal, UserSubject("mal"), RoleAdmin, AllScope); err == nil {
		t.Fatal("a group-derived Admin made a direct copy")
	}
	// the same holder may still make group bindings within what it holds
	if err := s.CheckBinding(mal, "group:kc:other", RoleAdmin, AllScope); err != nil {
		t.Fatalf("group binding within the ceiling refused: %v", err)
	}
	// a direct Admin plus a group-derived global role still cannot grant Super admin
	s.AddBinding(RoleAdmin, UserSubject("mal"), AllScope)
	mal = s.Principal("mal", "mal")
	if err := s.CheckBinding(mal, UserSubject("mal"), RoleSuperAdmin, AllScope); err == nil {
		t.Fatal("direct Admin + group global role minted Super admin")
	}
	if err := s.CheckBinding(mal, UserSubject("x"), RoleAdmin, AllScope); err != nil {
		t.Fatalf("a direct Admin may grant Admin: %v", err)
	}
	// only a direct Super admin grants Super admin
	s.AddBinding(RoleSuperAdmin, UserSubject("root"), AllScope)
	if err := s.CheckBinding(s.Principal("root", "root"), UserSubject("x"), RoleSuperAdmin, AllScope); err != nil {
		t.Fatalf("a Super admin may grant Super admin: %v", err)
	}
}

func lose(b bool, _ error) bool { return b }
