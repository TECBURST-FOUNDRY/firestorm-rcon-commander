// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/audit"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/config"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
)

type roleBinding struct {
	ID       int64      `json:"id"`
	UserID   string     `json:"userId"`
	Username string     `json:"username"`
	Scope    rbac.Scope `json:"scope"`
}

type roleBody struct {
	ID          string        `json:"id"`
	Name        string        `json:"name"`
	Builtin     bool          `json:"builtin"`
	Editable    bool          `json:"editable"`
	Permissions []string      `json:"permissions"`
	Bindings    []roleBinding `json:"bindings"`
	// RequireTwoFactor: whoever holds the role must log in with a second factor. Editable on every role, built-in
	// ones included (their permissions are not).
	RequireTwoFactor bool `json:"requireTwoFactor"`
	// Managed: the config file owns the role (read-only here).
	Managed bool `json:"managed"`
}

type permBody struct {
	Permission string `json:"permission"`
	Global     bool   `json:"global"`
	Group      string `json:"group"`
	// Requires is the permission this one cannot work without ("" = none).
	Requires string `json:"requires"`
}

func (s *Server) roleBody(role rbac.Role) roleBody {
	out := roleBody{ID: role.ID, Name: role.Name, Builtin: role.Builtin, Editable: !role.Builtin, Permissions: []string{}, Bindings: []roleBinding{}, RequireTwoFactor: role.RequireTwoFactor, Managed: role.Managed}
	for _, p := range role.Perms {
		out.Permissions = append(out.Permissions, string(p))
	}
	for _, b := range s.d.RBAC.BindingsOfRole(role.ID) {
		rb := roleBinding{ID: b.ID, Username: b.Subject, Scope: b.Scope}
		if uid, ok := strings.CutPrefix(b.Subject, "user:"); ok {
			rb.UserID = uid
			if u, ok := s.d.Auth.UserByID(uid); ok {
				rb.Username = u.Username
			}
		}
		out.Bindings = append(out.Bindings, rb)
	}
	return out
}

func (s *Server) listRoles(w http.ResponseWriter, r *http.Request) {
	var roles []roleBody
	for _, t := range rbac.Templates() { // templates first, in their own order
		roles = append(roles, s.roleBody(t))
	}
	var custom []rbac.Role
	for _, role := range s.d.RBAC.Roles() {
		if !role.Builtin {
			custom = append(custom, role)
		}
	}
	sort.Slice(custom, func(a, b int) bool { return strings.ToLower(custom[a].Name) < strings.ToLower(custom[b].Name) })
	for _, role := range custom {
		roles = append(roles, s.roleBody(role))
	}
	cat := make([]permBody, 0, len(rbac.Catalogue))
	for _, i := range rbac.Catalogue {
		if i.Perm == rbac.SettingsManage {
			continue // guards no route: the editor does not offer it (a role that holds it keeps it and stays valid)
		}
		cat = append(cat, permBody{string(i.Perm), i.Global, i.Group, string(rbac.Requires(i.Perm))})
	}
	writeJSON(w, 200, map[string]any{"roles": roles, "catalogue": cat})
}

func permsOf(in []string) []rbac.Perm {
	out := make([]rbac.Perm, len(in))
	for i, p := range in {
		out[i] = rbac.Perm(p)
	}
	return out
}

func (s *Server) createRole(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name             string   `json:"name"`
		Permissions      []string `json:"permissions"`
		RequireTwoFactor bool     `json:"requireTwoFactor"`
	}
	if !decode(w, r, &in) {
		return
	}
	unlock, ok := s.lockAdmin(w, r, rbac.RBACManage)
	if !ok {
		return
	}
	defer unlock()
	if !s.needFresh(w, r) { // creates or widens access: a stolen cookie is not enough, the person checks again
		return
	}
	// the id is a stand-in: an entry of the hand-over check needs one
	if perms, err := rbac.NormalizePerms(permsOf(in.Permissions)); err == nil && !s.mayHandOverRole(w, r, rbac.Role{ID: "new", Name: strings.TrimSpace(in.Name), Perms: perms}, false, in.Name) {
		return // a name the file's bindings use: they are handed to this role at the next apply
	}
	// the flag is checked and written with the role: a refusal leaves nothing behind, and every role made has its row
	role, err := s.d.RBAC.CreateRoleWith(s.pr(r).Principal, in.Name, permsOf(in.Permissions), in.RequireTwoFactor)
	if err != nil {
		failAdmin(w, err)
		return
	}
	s.audit(r, audit.RoleCreate, "", role.Name, role.ID)
	if in.RequireTwoFactor {
		s.audit(r, audit.RoleTwoFactor, "", role.Name, "on")
	}
	writeJSON(w, 201, s.roleBody(role))
}

func (s *Server) patchRole(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name             *string  `json:"name"`
		Permissions      []string `json:"permissions"`
		RequireTwoFactor *bool    `json:"requireTwoFactor"`
	}
	if !decode(w, r, &in) {
		return
	}
	id := r.PathValue("id")
	unlock, ok := s.lockAdmin(w, r, rbac.RBACManage)
	if !ok {
		return
	}
	defer unlock()
	if !s.needFresh(w, r) { // creates or widens access: a stolen cookie is not enough, the person checks again
		return
	}
	if s.d.RBAC.RoleManaged(id) {
		writeManaged(w, "role")
		return
	}
	var perms []rbac.Perm
	if in.Permissions != nil {
		perms = permsOf(in.Permissions)
	}
	if cur, found := s.d.RBAC.Role(id); found && !cur.Builtin {
		after := cur // what the role will be: the hand-over is judged with the resulting permissions
		if in.Permissions != nil {
			if norm, err := rbac.NormalizePerms(perms); err == nil { // an invalid list is refused by UpdateRole
				after.Perms = norm
			}
		}
		var names []string
		grow := rbac.PermsGrow(cur.Perms, after.Perms)
		switch {
		case in.Name != nil && !strings.EqualFold(cur.Name, strings.TrimSpace(*in.Name)):
			after.Name = strings.TrimSpace(*in.Name)
			names = []string{cur.Name, after.Name}
		case grow:
			names = []string{cur.Name}
		}
		if !s.mayHandOverRole(w, r, after, grow, names...) {
			return
		}
	}
	if in.Name != nil || in.Permissions != nil || in.RequireTwoFactor == nil { // a built-in role only takes the two-factor flag
		if err := s.d.RBAC.UpdateRole(s.pr(r).Principal, id, in.Name, perms); err != nil {
			failAdmin(w, err)
			return
		}
	}
	if in.RequireTwoFactor != nil {
		if err := s.d.RBAC.SetRequireTwoFactor(s.pr(r).Principal, id, *in.RequireTwoFactor); err != nil {
			failAdmin(w, err)
			return
		}
		role, _ := s.d.RBAC.Role(id)
		onoff := "off"
		if *in.RequireTwoFactor {
			onoff = "on"
		}
		s.audit(r, audit.RoleTwoFactor, "", role.Name, onoff)
	}
	role, _ := s.d.RBAC.Role(id)
	s.audit(r, audit.RoleUpdate, "", role.Name, id)
	writeJSON(w, 200, s.roleBody(role))
}

// mayHandOverRole is mayHandOver for the bindings the file keeps under the role names: a name the file's bindings use
// stands for the role the moment it carries that name (made, renamed onto it) or grows, so whoever does it hands
// those bindings over, as they would apply to role (its resulting name and permissions). The one check for create,
// rename and growth. No name: nothing to hand over. When the permissions grow (grow), also every binding of the file
// that resolves to this role by its id, pinned to it or not: a pin spares a rename, not new permissions.
func (s *Server) mayHandOverRole(w http.ResponseWriter, r *http.Request, role rbac.Role, grow bool, names ...string) bool {
	var entries []config.Waiting
	for _, n := range names {
		entries = append(entries, s.fileBindingsOfRoleName(strings.TrimSpace(n), role)...)
	}
	if grow {
		entries = append(entries, s.fileBindingsOfRole(role)...)
	}
	return s.mayHandOver(w, r, entries)
}

func (s *Server) deleteRole(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	unlock, ok := s.lockAdmin(w, r, rbac.RBACManage)
	if !ok {
		return
	}
	defer unlock()
	if !s.needFresh(w, r) { // creates or widens access: a stolen cookie is not enough, the person checks again
		return
	}
	if s.d.RBAC.RoleManaged(id) {
		writeManaged(w, "role")
		return
	}
	role, _ := s.d.RBAC.Role(id)
	if err := s.d.RBAC.DeleteRole(s.pr(r).Principal, id); err != nil {
		failAdmin(w, err)
		return
	}
	s.audit(r, audit.RoleDelete, "", role.Name, id)
	w.WriteHeader(204)
}

// ---- access: check and scope targets ----

type viaBody struct {
	BindingID int64      `json:"bindingId"`
	RoleID    string     `json:"roleId"`
	RoleName  string     `json:"roleName"`
	Scope     rbac.Scope `json:"scope"`
}

type checkBody struct {
	Permission string    `json:"permission"`
	Global     bool      `json:"global"`
	Allowed    bool      `json:"allowed"`
	Reason     string    `json:"reason,omitempty"`
	Via        []viaBody `json:"via"`
}

// checkAccess answers "may user X do P on server S, and which bindings decide";
// without `permission` it answers for every permission (the matrix).
func (s *Server) checkAccess(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	u, ok := s.d.Auth.UserByID(q.Get("user"))
	if !ok {
		writeErr(w, 404, "not_found", nil)
		return
	}
	server := q.Get("server")
	if server != "" {
		if _, ok := s.d.Fleet.Get(server); !ok {
			writeErr(w, 404, "not_found", nil)
			return
		}
	}
	var perms []rbac.Perm
	if p := q.Get("permission"); p != "" {
		if !rbac.Known(rbac.Perm(p)) {
			writeErr(w, 400, "bad_request", map[string]string{"field": "permission"})
			return
		}
		perms = []rbac.Perm{rbac.Perm(p)}
	} else {
		for _, i := range rbac.Catalogue {
			perms = append(perms, i.Perm)
		}
	}
	pr := s.d.RBAC.Principal(u.ID, u.Username)
	out := make([]checkBody, 0, len(perms))
	for _, perm := range perms {
		if server == "" && !rbac.IsGlobal(perm) {
			writeErr(w, 400, "bad_request", map[string]string{"field": "server"})
			return
		}
		d := s.d.RBAC.Explain(pr, perm, server)
		c := checkBody{Permission: string(perm), Global: rbac.IsGlobal(perm), Allowed: d.Allowed, Reason: d.Reason, Via: []viaBody{}}
		if u.Disabled {
			c.Allowed, c.Reason = false, "disabled"
		} else {
			for _, v := range d.Via {
				name := v.RoleID
				if role, ok := s.d.RBAC.Role(v.RoleID); ok {
					name = role.Name
				}
				c.Via = append(c.Via, viaBody{v.BindingID, v.RoleID, name, v.Scope})
			}
		}
		out = append(out, c)
	}
	writeJSON(w, 200, map[string]any{"user": u.Username, "server": server, "checks": out})
}

// accessTargets lists what a scope and a check can name: every server with its tags,
// every tag with its server count and every account. A caller with rbac.manage needs the whole
// fleet to build a binding, whether or not it may open the servers.
func (s *Server) accessTargets(w http.ResponseWriter, r *http.Request) {
	type srv struct {
		ID   string   `json:"id"`
		Name string   `json:"name"`
		Tags []string `json:"tags"`
	}
	type tag struct {
		Tag     string `json:"tag"`
		Servers int    `json:"servers"`
	}
	servers, counts := []srv{}, map[string]int{}
	for _, sum := range s.d.Fleet.List() {
		tags := sum.Tags
		if tags == nil {
			tags = []string{}
		}
		servers = append(servers, srv{sum.ID, sum.Name, tags})
		for _, t := range tags {
			counts[t]++
		}
	}
	tags := []tag{}
	for t, n := range counts {
		tags = append(tags, tag{t, n})
	}
	sort.Slice(tags, func(a, b int) bool { return tags[a].Tag < tags[b].Tag })
	type usr struct {
		ID          string `json:"id"`
		Username    string `json:"username"`
		DisplayName string `json:"displayName"`
		Status      string `json:"status"`
	}
	users := []usr{}
	if list, err := s.d.Auth.ListUsers(); err == nil {
		for _, u := range list {
			users = append(users, usr{u.ID, u.Username, u.DisplayName, u.Status})
		}
	}
	writeJSON(w, 200, map[string]any{"servers": servers, "tags": tags, "users": users})
}

// ---- audit ----

func (s *Server) auditLog(w http.ResponseWriter, r *http.Request) {
	qv := r.URL.Query()
	limit, offset := pageParams(r)
	q := audit.Query{Actor: qv.Get("actor"), ServerID: qv.Get("server"), Action: qv.Get("action"), Limit: limit, Offset: offset}
	for _, f := range []struct {
		name string
		dst  *time.Time
	}{{"from", &q.From}, {"to", &q.To}} {
		if v := qv.Get(f.name); v != "" {
			t, err := time.Parse(time.RFC3339, v)
			if err != nil {
				writeErr(w, 400, "bad_request", map[string]string{"field": f.name})
				return
			}
			*f.dst = t
		}
	}
	p := s.pr(r).Principal
	everywhere := s.d.RBAC.All(p, rbac.AuditView)
	vis := s.visible(r)
	if !everywhere { // a scoped reader: its servers only; no global rows, no deleted servers
		q.Restrict = true
		for _, id := range s.d.RBAC.ServersWith(p, rbac.AuditView) {
			if vis[id] {
				q.Servers = append(q.Servers, id)
			}
		}
	} else { // audit.view everywhere still shows only servers the reader may view
		for _, ref := range s.d.RBAC.Servers() {
			if !vis[ref.ID] {
				q.Exclude = append(q.Exclude, ref.ID)
			}
		}
	}
	rows, total, err := s.d.Audit.Search(q)
	if err != nil {
		writeInternal(w, err)
		return
	}
	opened := map[string]bool{}
	for i, e := range rows {
		var sees bool
		if _, known := s.d.RBAC.Tags(e.ServerID); known && e.ServerID != "" {
			sees = s.can(r, rbac.PlayersViewIdentifiers, e.ServerID)
		} else { // global rows and rows of deleted servers: only with the permission on every server
			sees = s.d.RBAC.All(p, rbac.PlayersViewIdentifiers)
		}
		if !sees {
			rows[i].Target, rows[i].Detail = s.d.Keys.RedactLine(e.Target), s.d.Keys.RedactLine(e.Detail)
			continue
		}
		if s.d.Keys.RedactLine(e.Target) != e.Target || s.d.Keys.RedactLine(e.Detail) != e.Detail {
			opened[e.ServerID] = true
		}
	}
	for id := range opened {
		s.openedIdentifiers(r, id, "audit")
	}
	writePage(w, rows, total)
}
