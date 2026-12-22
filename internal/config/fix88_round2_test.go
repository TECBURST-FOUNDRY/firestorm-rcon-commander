// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

// Round 2, point 7: a role name of the file that is pinned to a role made in the UI keeps applying after the role
// was renamed; the status says so (role_renamed), as it does for servers (server_renamed), so the file gets updated.
func TestRenamedPinnedRoleIsReportedAsRoleRenamed(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.user("bob")
	role, err := e.rb.CreateRole(nil, "Ops", []rbac.Perm{rbac.ServersView})
	if err != nil {
		t.Fatal(err)
	}
	src := "version: 1\nbindings:\n  - role: Ops\n    user: bob\n    scope: {kind: all}\n"
	if res := e.mustRun(src); len(res.Warnings) != 0 {
		t.Fatalf("warnings before the rename: %+v", res.Warnings)
	}
	newName := "Operators"
	if err := e.rb.UpdateRole(nil, role.ID, &newName, nil); err != nil {
		t.Fatal(err)
	}
	res := e.mustRun(src)
	found := 0
	for _, w := range res.Warnings {
		if w.Code == "role_renamed" {
			found++
			if w.Line != 3 || w.Path != "bindings[0].role" {
				t.Errorf("the warning points to %d:%d %s", w.Line, w.Column, w.Path)
			}
		}
	}
	if found != 1 {
		t.Fatalf("role_renamed warnings: %d (%+v)", found, res.Warnings)
	}
	// the file follows the rename: no warning any more
	if res := e.mustRun("version: 1\nbindings:\n  - role: Operators\n    user: bob\n    scope: {kind: all}\n"); len(res.Warnings) != 0 {
		t.Fatalf("warnings after the file followed: %+v", res.Warnings)
	}
}

// allRoles and anyRole: the file in use is read twice (as it is and as it was last applied), so an entry may come
// twice.
func allRoles(ws []Waiting, id string) bool {
	for _, w := range ws {
		if w.Role.ID != id {
			return false
		}
	}
	return len(ws) > 0
}

func anyRole(ws []Waiting, id string) bool {
	for _, w := range ws {
		if w.Role.ID == id {
			return true
		}
	}
	return false
}

func pinsRead(q string) bool { return strings.Contains(q, "FROM settings WHERE key=?") }

// appliedFile applies a file from disk and returns the manager that holds it.
func (e *env) appliedFile(src string) *Manager {
	e.t.Helper()
	path := filepath.Join(e.dir, "commander.yaml")
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		e.t.Fatal(err)
	}
	m := e.manager(path)
	if st := m.Reload("start", nil, false); st.Error != nil {
		e.t.Fatalf("refused: %+v", st.Error.Problems)
	}
	return m
}

const opsBobFile = "version: 1\nbindings:\n  - role: Ops\n    user: bob\n    scope: {kind: all}\n"

// Round 2, point 10: the pin lookup of fileRole: a name pinned to a role made in the UI stays that role for the
// check of the names the file holds, whoever carries the name now.
func TestFileRoleFollowsThePinNotTheName(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.user("bob")
	pinned, err := e.rb.CreateRole(nil, "Ops", []rbac.Perm{rbac.ServersView})
	if err != nil {
		t.Fatal(err)
	}
	m := e.appliedFile(opsBobFile)
	gone := "Ops old"
	if err := e.rb.UpdateRole(nil, pinned.ID, &gone, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := e.rb.CreateRole(nil, "Ops", []rbac.Perm{rbac.ServersView, rbac.ConsoleRun, rbac.PlayersViewIdentifiers}); err != nil { // another role takes the name
		t.Fatal(err)
	}
	if ws := m.FileBindingsOfUser("bob"); !allRoles(ws, pinned.ID) {
		t.Fatalf("the name followed the new holder: %+v (pinned %s)", ws, pinned.ID)
	}
}

// Round 2, point 9: a pin that cannot be read refuses (the entry is held to the strictest grant) instead of being
// read as "no pin".
func TestUnreadablePinsHoldTheEntriesToTheStrictestGrant(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.user("bob")
	if _, err := e.rb.CreateRole(nil, "Ops", []rbac.Perm{rbac.ServersView}); err != nil {
		t.Fatal(err)
	}
	m := e.appliedFile(opsBobFile)
	if ws := m.FileBindingsOfUser("bob"); len(ws) == 0 || allRoles(ws, rbac.RoleSuperAdmin) {
		t.Fatalf("the entry before the failure: %+v", ws)
	}
	storetest.Fail(t, e.st, pinsRead)
	if ws := m.FileBindingsOfUser("bob"); !anyRole(ws, rbac.RoleSuperAdmin) {
		t.Fatalf("an unreadable pin did not refuse: %+v", ws)
	}
	// the names a role is renamed from or onto
	storetest.Fail(t, e.st, pinsRead)
	if ws := m.FileBindingsOfRoleName("Ops", rbac.Role{ID: "x", Name: "Ops"}); !anyRole(ws, rbac.RoleSuperAdmin) {
		t.Fatalf("FileBindingsOfRoleName with an unreadable pin: %+v", ws)
	}
}

// Round 2, point 9: nor does an unreadable server pin let a server through that the file holds a name for.
func TestUnreadableServerPinsHoldTheServerName(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id := e.server("EU One")
	m := e.appliedFile("version: 1\nserverTags:\n  - server: EU One\n    tags: [eu]\n")
	// the entry is pinned to the server that asks, so it passes unchecked ...
	if ws := m.FileEntriesOfServer("EU One", id); len(ws) != 0 {
		t.Fatalf("the pinned server is held: %+v", ws)
	}
	// ... unless the pin cannot be read
	storetest.Fail(t, e.st, pinsRead)
	if ws := m.FileEntriesOfServer("EU One", id); len(ws) == 0 {
		t.Fatal("an unreadable pin let the server through")
	}
}
