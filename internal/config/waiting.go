// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package config

import (
	"fmt"
	"strings"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
)

// Waiting is something the file in use gives to a name that does not exist yet (or not yet as the file sees it): the
// person who creates that account or server hands it over, so the person must be able to grant it.
type Waiting struct {
	// Description names the entry for the answer ("Super admin, all servers").
	Description string
	// Subject is a stand-in for the future holder: a user subject, or a group subject for group and Discord bindings.
	Subject string
	Role    rbac.Role
	Scope   rbac.Scope
	// Tags: the entry only gives tags to a server (checked against servers.tags by the caller).
	Tags []string
}

// fileRole finds the role a binding names, as the next apply will use it. A built-in role is always the built-in
// definition (the apply never takes a file's entry of that name). A file's entry that shares its name with a role made
// in the UI cannot be told apart from that role before the file is fixed, so it does not resolve (the caller holds it
// to the strictest grant); a file's entry of its own is what the next apply writes.
func (e *Engine) fileRole(f *File, name string) (rbac.Role, bool) {
	name = strings.TrimSpace(name)
	_, roles := e.RBAC.Snapshot()
	// a role made in the UI that the name is pinned to is what the apply resolves to, whatever it is called now. A pin
	// that cannot be read decides nothing: the entry does not resolve, and the caller holds it to the strictest grant.
	pins, err := loadPinsOf(e.DB, SettingRolePins)
	if err != nil {
		return rbac.Role{}, false
	}
	if r, ok := pinnedRole(pins, strings.ToLower(name), roles); ok && !fileDefines(f, name) {
		return r, true
	}
	var existing *rbac.Role
	for _, r := range roles {
		if !strings.EqualFold(r.Name, name) {
			continue
		}
		if r.Builtin {
			return r, true
		}
		r := r
		existing = &r
	}
	for _, fr := range f.Roles {
		if !strings.EqualFold(strings.TrimSpace(fr.Name), name) {
			continue
		}
		if existing != nil && !existing.Managed {
			return rbac.Role{}, false
		}
		perms := make([]rbac.Perm, 0, len(fr.Permissions))
		for _, s := range fr.Permissions {
			perms = append(perms, rbac.Perm(s))
		}
		norm, err := rbac.NormalizePerms(perms)
		if err != nil {
			return rbac.Role{}, false
		}
		return rbac.Role{ID: rbac.ConfigRoleID(name), Name: name, Perms: norm, RequireTwoFactor: fr.RequireTwoFactor}, true
	}
	if existing != nil {
		return *existing, true
	}
	return rbac.Role{}, false
}

// serverState is what a server name of the file stands for.
type serverState int

const (
	// serverAbsent: no server has this name and no pin names one.
	serverAbsent serverState = iota
	// serverLive: the name resolves to a server that exists.
	serverLive
	// serverDeleted: the name is pinned to a server that was deleted (a tombstone). The entry applies to no server and
	// the name is never looked up again for it: the server that takes the name later does not inherit the entry.
	serverDeleted
)

// serverIDOf resolves a server name of the file the way an apply does: by its pin, else by its name.
func (e *Engine) serverIDOf(name string) (string, serverState) {
	key := strings.ToLower(strings.TrimSpace(name))
	pins, err := loadPins(e.DB) // an apply reads the pins itself and stops when it cannot
	if err != nil {
		return "", serverAbsent // this only judges which entries wait: unreadable pins hold the name (a caller treats "absent" as held)
	}
	ids, names := map[string]string{}, map[string]string{}
	for _, s := range e.Fleet.List() {
		ids[strings.ToLower(s.Name)] = s.ID
		names[s.ID] = s.Name
	}
	return pickServer(key, pins, ids, names)
}

// pickServer is the choice of resolveServer without its side effects. A pin is final: a pinned server that is gone
// leaves a tombstone, never a lookup by name (server ids are never reused, so the pin can never match another server).
func pickServer(key string, pins, ids, names map[string]string) (string, serverState) {
	if pid, ok := pins[key]; ok {
		if _, live := names[pid]; live {
			return pid, serverLive
		}
		return pid, serverDeleted
	}
	if id, ok := ids[key]; ok {
		return id, serverLive
	}
	return "", serverAbsent
}

func (e *Engine) scopeOfEntry(fs Scope) (rbac.Scope, bool) {
	sc := rbac.Scope{Kind: fs.Kind, Tags: fs.Tags}
	if fs.Kind == rbac.ScopeServers {
		for _, n := range fs.Servers {
			id, st := e.serverIDOf(n)
			if st == serverAbsent {
				return sc, false
			}
			sc.Servers = append(sc.Servers, id) // a tombstone keeps its retired id: it grants nothing
		}
	}
	return rbac.NormalizeScope(sc), true
}

func describe(role string, sc Scope) string {
	switch sc.Kind {
	case rbac.ScopeTags:
		return fmt.Sprintf("%s, tags %s", role, strings.Join(sc.Tags, ", "))
	case rbac.ScopeServers:
		return fmt.Sprintf("%s, servers %s", role, strings.Join(sc.Servers, ", "))
	}
	return role + ", all servers"
}

// strictest is what an entry that cannot be resolved (an unknown role, an unknown server) is held to: the file may be
// fixed and applied any moment, so the creator must be able to grant the most there is.
func strictest(description string) Waiting {
	return Waiting{Description: description, Subject: rbac.UserSubject(""), Role: rbac.Role{ID: rbac.RoleSuperAdmin, Name: "Super admin"}, Scope: rbac.AllScope}
}

// fileDefines says whether a role entry of the file has this name.
func fileDefines(f *File, name string) bool {
	for _, fr := range f.Roles {
		if strings.EqualFold(strings.TrimSpace(fr.Name), strings.TrimSpace(name)) {
			return true
		}
	}
	return false
}

// FileBindingsOfRoleName lists the bindings of the file in use that name a role, as they would apply to role (the
// one that is being renamed from or onto that name). A name that is pinned to a role made in the UI is not listed:
// its bindings follow the pinned role whatever any role is called.
func (m *Manager) FileBindingsOfRoleName(name string, role rbac.Role) []Waiting {
	name = strings.TrimSpace(name)
	pins, err := loadPinsOf(m.Engine.DB, SettingRolePins)
	if err != nil { // an unreadable pin: the name may be pinned or not, so the strictest grant is asked
		return []Waiting{strictest(name + " (pins unreadable)")}
	}
	_, roles := m.Engine.RBAC.Snapshot()
	if _, pinned := pinnedRole(pins, strings.ToLower(name), roles); pinned {
		return nil
	}
	var out []Waiting
	for _, f := range m.activeFiles() {
		for _, fb := range f.Bindings {
			if !strings.EqualFold(strings.TrimSpace(fb.Role), name) {
				continue
			}
			subject := rbac.UserSubject("")
			if fb.User == "" {
				subject = rbac.GroupSubject("", "x")
			}
			sc, ok := m.Engine.scopeOfEntry(fb.Scope)
			if !ok {
				out = append(out, strictest(describe(role.Name, fb.Scope)+" (unresolved)"))
				continue
			}
			out = append(out, Waiting{Description: describe(name, fb.Scope), Subject: subject, Role: role, Scope: sc})
		}
	}
	return out
}

// FileBindingsOfRole lists every binding of the file in use whose role name resolves to this role (by its id, as the
// next apply resolves it: a name pinned to it counts whatever the role is called now), as they would apply to role (its
// resulting permissions). It is for a role that grows: a binding the file keeps for the role, pinned or not, hands the
// new permissions to its holder at the next apply. A name that does not resolve is not listed (FileBindingsOfRoleName
// holds the names a role carries or is renamed from).
func (m *Manager) FileBindingsOfRole(role rbac.Role) []Waiting {
	var out []Waiting
	for _, f := range m.activeFiles() {
		for _, fb := range f.Bindings {
			r, ok := m.Engine.fileRole(f, fb.Role)
			if !ok || r.ID != role.ID {
				continue
			}
			subject := rbac.UserSubject("")
			if fb.User == "" {
				subject = rbac.GroupSubject("", "x")
			}
			sc, ok := m.Engine.scopeOfEntry(fb.Scope)
			if !ok {
				out = append(out, strictest(describe(fb.Role, fb.Scope)+" (unresolved)"))
				continue
			}
			out = append(out, Waiting{Description: describe(fb.Role, fb.Scope), Subject: subject, Role: role, Scope: sc})
		}
	}
	return out
}

// FileBindingsOfUser lists the bindings of the file in use that name this account, whether or not it exists yet. It
// reads what it can of a file that is refused, and of the last file that was applied: either may be applied next.
func (m *Manager) FileBindingsOfUser(name string) []Waiting {
	var out []Waiting
	for _, f := range m.activeFiles() {
		for _, fb := range f.Bindings {
			if fb.User == "" || !strings.EqualFold(strings.TrimSpace(fb.User), strings.TrimSpace(name)) {
				continue
			}
			role, ok := m.Engine.fileRole(f, fb.Role)
			if !ok {
				out = append(out, strictest(fb.Role+" (unresolved)"))
				continue
			}
			sc, ok := m.Engine.scopeOfEntry(fb.Scope)
			if !ok {
				out = append(out, strictest(describe(role.Name, fb.Scope)+" (unresolved)"))
				continue
			}
			out = append(out, Waiting{Description: describe(role.Name, fb.Scope), Subject: rbac.UserSubject(""), Role: role, Scope: sc})
		}
	}
	return out
}

// FileEntriesOfServer lists what the file in use gives to a server of this name: its tags, the bindings that reach it
// through those tags, and the bindings that name it in a servers scope. Every name a file uses is held, whatever it
// resolves to now (a free name, a name pinned to another server, a tombstone), unless it is pinned to the server that
// asks (id; "" when the server is being created).
func (m *Manager) FileEntriesOfServer(name, id string) []Waiting {
	var out []Waiting
	for _, f := range m.activeFiles() {
		held := func(n string) bool {
			if !strings.EqualFold(strings.TrimSpace(n), strings.TrimSpace(name)) {
				return false
			}
			if pid, st := m.Engine.serverIDOf(n); id != "" && st == serverLive && pid == id {
				return false
			}
			return true
		}
		subjectOf := func(fb Binding) string {
			if fb.User == "" {
				return rbac.GroupSubject("", "x")
			}
			return rbac.UserSubject("")
		}
		for _, st := range f.ServerTags {
			if len(st.Tags) == 0 || !held(st.Server) {
				continue
			}
			out = append(out, Waiting{Description: "tags " + strings.Join(st.Tags, ", "), Tags: st.Tags})
			for _, fb := range f.Bindings {
				if fb.Scope.Kind != rbac.ScopeTags {
					continue
				}
				var hit []string
				for _, t := range fb.Scope.Tags {
					for _, u := range st.Tags {
						if t == u {
							hit = append(hit, t)
						}
					}
				}
				if len(hit) == 0 {
					continue
				}
				role, ok := m.Engine.fileRole(f, fb.Role)
				if !ok {
					out = append(out, strictest(fb.Role+" (unresolved)"))
					continue
				}
				out = append(out, Waiting{Description: describe(role.Name, fb.Scope), Subject: subjectOf(fb), Role: role, Scope: rbac.NormalizeScope(rbac.Scope{Kind: rbac.ScopeTags, Tags: hit})})
			}
		}
		for _, fb := range f.Bindings {
			if fb.Scope.Kind != rbac.ScopeServers {
				continue
			}
			names := false
			for _, n := range fb.Scope.Servers {
				names = names || held(n)
			}
			if !names {
				continue
			}
			role, ok := m.Engine.fileRole(f, fb.Role)
			if !ok {
				out = append(out, strictest(fb.Role+" (unresolved)"))
				continue
			}
			// the server being created has no id yet: the creator must hold the role everywhere
			sc := rbac.AllScope
			if id != "" {
				sc = rbac.Scope{Kind: rbac.ScopeServers, Servers: []string{id}}
			}
			out = append(out, Waiting{Description: describe(role.Name, fb.Scope), Subject: subjectOf(fb), Role: role, Scope: sc})
		}
	}
	return out
}

// activeFiles are the files that may be applied next: the file in use as far as it can be read (a file with problems
// is refused as a whole, but whatever it names will count the moment it is fixed), and the last file that was applied
// (the one in use may not be YAML at all). A check that reads only a clean parse would fail open.
func (m *Manager) activeFiles() []*File {
	var out []*File
	if b, err := m.Current(); err == nil {
		if f, _ := Parse(b); f != nil {
			out = append(out, f)
		}
	}
	m.mu.Lock()
	if m.lastGood != nil {
		out = append(out, m.lastGood)
	}
	m.mu.Unlock()
	return out
}
