// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package rbac

import (
	"fmt"
	"sort"
	"strings"
)

// Scope kinds of a binding.
const (
	ScopeAll     = "all"
	ScopeServers = "servers"
	ScopeTags    = "tags"
)

// Scope says which servers a binding covers.
type Scope struct {
	Kind    string   `json:"kind"`
	Servers []string `json:"servers,omitempty"`
	Tags    []string `json:"tags,omitempty"`
}

// AllScope covers every server.
var AllScope = Scope{Kind: ScopeAll}

// Covers reports whether the scope includes a server with these (current) tags.
func (s Scope) Covers(serverID string, tags []string) bool {
	switch s.Kind {
	case ScopeAll:
		return true
	case ScopeServers:
		for _, id := range s.Servers {
			if id == serverID {
				return true
			}
		}
	case ScopeTags:
		for _, t := range s.Tags {
			for _, u := range tags {
				if t == u {
					return true
				}
			}
		}
	}
	return false
}

// grant is one binding resolved to the permissions of its role.
type grant struct {
	ID    int64 // binding id
	Role  string
	Perms map[Perm]bool
	Scope Scope
	// Direct is true when the binding names the user itself (not a group or a Discord role)
	Direct bool
}

// Principal is who acts: a user with the grants of all bindings that apply.
type Principal struct {
	UserID   string
	Username string
	grants   []grant
	// token marks the principal of an API token: it never holds the permissions in tokenForbidden, whatever its
	// bindings say. limit (user-owned tokens) is the owner's direct authority: the token may do only what the owner
	// may do now, so a demoted owner does not leave a token with the old grants.
	token bool
	limit *Principal
}

// Can evaluates perm for a server with the given current tags. Global-only
// permissions count only from scope-all bindings (serverID is ignored);
// console.run is effective only together with players.view_identifiers.
func (p *Principal) Can(perm Perm, serverID string, tags []string) bool {
	if p == nil || !Known(perm) {
		return false
	}
	if p.token && tokenForbidden[perm] {
		return false
	}
	if p.limit != nil && !p.limit.Can(perm, serverID, tags) {
		return false
	}
	if req := Requires(perm); req != "" && !p.Can(req, serverID, tags) {
		return false
	}
	global := IsGlobal(perm)
	for _, g := range p.grants {
		if !g.Perms[perm] {
			continue
		}
		if global {
			if g.Scope.Kind == ScopeAll {
				return true
			}
			continue
		}
		if g.Scope.Covers(serverID, tags) {
			return true
		}
	}
	return false
}

// holdsForTag reports whether p holds perm through a grant that covers the
// tag itself (scope all, or a tags scope containing it), not merely the servers
// that carry the tag now: such a grant keeps covering servers tagged later.
// A permission that needs another (console.run) needs that one the same way.
//
// It looks at the grants of a person only and ignores the token rules (token, limit): every caller passes the actor of a
// session (mayGrant, the user check under rbac.manage), and a token never holds a permission that decides this
// (review of PR #54, minor 11). A caller that could hold a token principal must go through Can.
func (p *Principal) holdsForTag(perm Perm, tag string) bool {
	if p == nil || !Known(perm) {
		return false
	}
	if req := Requires(perm); req != "" && !p.holdsForTag(req, tag) {
		return false
	}
	for _, g := range p.grants {
		if !g.Perms[perm] {
			continue
		}
		if g.Scope.Kind == ScopeAll {
			return true
		}
		if g.Scope.Kind == ScopeTags {
			for _, t := range g.Scope.Tags {
				if t == tag {
					return true
				}
			}
		}
	}
	return false
}

// Why returns the role that grants perm on the server ("" = denied).
func (p *Principal) Why(perm Perm, serverID string, tags []string) string {
	if !p.Can(perm, serverID, tags) {
		return ""
	}
	global := IsGlobal(perm)
	for _, g := range p.grants {
		if g.Perms[perm] && ((global && g.Scope.Kind == ScopeAll) || (!global && g.Scope.Covers(serverID, tags))) {
			return g.Role
		}
	}
	return ""
}

// HasTagScope reports whether any grant depends on tags.
func (p *Principal) HasTagScope() bool {
	for _, g := range p.grants {
		if g.Scope.Kind == ScopeTags {
			return true
		}
	}
	return false
}

// NewPrincipal builds a principal from resolved grants (tests, service).
func NewPrincipal(userID, username string, bs []Binding, roles func(id string) (Role, bool)) *Principal {
	p := &Principal{UserID: userID, Username: username}
	for _, b := range bs {
		r, ok := roles(b.RoleID)
		if !ok {
			continue
		}
		g := grant{ID: b.ID, Role: r.ID, Perms: map[Perm]bool{}, Scope: b.Scope, Direct: !IsGroupSubject(b.Subject)}
		for _, perm := range r.Perms {
			g.Perms[perm] = true
		}
		p.grants = append(p.grants, g)
	}
	return p
}

// directOnly is the principal as it stands through direct bindings only: what a group or a Discord role gives is
// decided by the provider, so it never authorises a direct grant (a member could keep a permanent copy).
func (p *Principal) directOnly() *Principal {
	if p == nil {
		return nil
	}
	d := &Principal{UserID: p.UserID, Username: p.Username}
	for _, g := range p.grants {
		if g.Direct {
			d.grants = append(d.grants, g)
		}
	}
	return d
}

// holdsDirectSuperAdmin says whether the principal has a direct Super admin binding with scope all.
func (p *Principal) holdsDirectSuperAdmin() bool {
	if p == nil {
		return false
	}
	for _, g := range p.grants {
		if g.Direct && g.Role == RoleSuperAdmin && g.Scope.Kind == ScopeAll {
			return true
		}
	}
	return false
}

// NoAccess reports whether the principal has no grant at all (a provider user
// who matches no binding: "waiting").
func (p *Principal) NoAccess() bool { return p == nil || len(p.grants) == 0 }

// Signature identifies the bindings behind the principal: two principals with the same signature hold the same
// grants. A stream compares it with a fresh one to see that access changed (a group lapsed, a binding moved).
func (p *Principal) Signature() string {
	if p == nil {
		return ""
	}
	ids := make([]int64, 0, len(p.grants))
	for _, g := range p.grants {
		ids = append(ids, g.ID)
	}
	sort.Slice(ids, func(a, b int) bool { return ids[a] < ids[b] })
	var b strings.Builder
	for _, id := range ids {
		fmt.Fprintf(&b, "%d,", id)
	}
	if p.limit != nil {
		b.WriteString("|" + p.limit.Signature())
	}
	return b.String()
}
