// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"net/http"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/bans"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
)

// reachSpec is where a ban holds: one server, servers with a tag, or all.
type reachSpec struct {
	Reach    string
	ServerID string
	Tags     []string
}

func specOf(b *bans.Ban) reachSpec {
	sp := reachSpec{Reach: b.Reach, Tags: b.Tags}
	if b.ServerID != nil {
		sp.ServerID = *b.ServerID
	}
	return sp
}

// reachEval answers every "may this principal ... on that reach" question of
// one request. It reads the fleet (servers and their live tags) once, so a
// list of bans costs one pass over the servers per ban, not one lock round
// per check (RBAC.Can reads the fleet on every call).
type reachEval struct {
	p    *rbac.Principal
	svc  *rbac.Service
	ids  []string
	tags map[string][]string
	seen map[string]bool // memo of visibleTags
}

func (s *Server) newReachEval(r *http.Request) *reachEval {
	e := &reachEval{p: s.pr(r).Principal, svc: s.d.RBAC, tags: map[string][]string{}}
	for _, ref := range s.d.RBAC.Servers() {
		e.ids = append(e.ids, ref.ID)
		e.tags[ref.ID] = ref.Tags
	}
	return e
}

// visibleTags are the tags that a server the principal may see carries.
func (e *reachEval) visibleTags() map[string]bool {
	if e.seen == nil {
		e.seen = map[string]bool{}
		for _, id := range e.ids {
			if e.has(rbac.ServersView, id) {
				for _, t := range e.tags[id] {
					e.seen[t] = true
				}
			}
		}
	}
	return e.seen
}

// has: does the principal hold perm on this server (false for an unknown one)?
func (e *reachEval) has(perm rbac.Perm, id string) bool {
	tags, ok := e.tags[id]
	return ok && e.p.Can(perm, id, tags)
}

// all: perm on every server, also those added later (a scope-all grant).
func (e *reachEval) all(perm rbac.Perm) bool { return e.svc.All(e.p, perm) }

// tagServers are the servers that carry a tag now.
func (e *reachEval) tagServers(tag string) []string {
	var out []string
	for _, id := range e.ids {
		for _, t := range e.tags[id] {
			if t == tag {
				out = append(out, id)
				break
			}
		}
	}
	return out
}

// reachIDs returns the servers a reach covers right now (tags are live).
func (e *reachEval) reachIDs(sp reachSpec) []string {
	switch sp.Reach {
	case bans.ReachServer:
		if _, ok := e.tags[sp.ServerID]; ok {
			return []string{sp.ServerID}
		}
		return nil
	case bans.ReachTags:
		var out []string
		seen := map[string]bool{}
		for _, t := range sp.Tags {
			for _, id := range e.tagServers(t) {
				if !seen[id] {
					seen[id] = true
					out = append(out, id)
				}
			}
		}
		return out
	}
	return e.ids
}

// verdict of a reach check.
type verdict int

const (
	reachOK verdict = iota
	// reachDenied: a server of the reach is outside the principal's scope.
	reachDenied
	// reachEmpty: the reach names a server or a tag that covers no server
	// now (unknown id, tag nobody carries).
	reachEmpty
)

// check: does the principal hold perm on every server of the reach? A reach
// of all servers needs a scope-all grant (servers added later are covered by
// the ban too). Every tag is judged by itself: it must cover a server now,
// and all of that tag's servers need the permission (a tag that is empty now
// would otherwise widen the ban later, past the actor's scope).
func (e *reachEval) check(perm rbac.Perm, sp reachSpec) verdict {
	switch sp.Reach {
	case bans.ReachAll:
		if e.all(perm) {
			return reachOK
		}
		return reachDenied
	case bans.ReachServer:
		if _, ok := e.tags[sp.ServerID]; !ok {
			return reachEmpty
		}
		if e.has(perm, sp.ServerID) {
			return reachOK
		}
		return reachDenied
	}
	v := reachOK
	for _, t := range sp.Tags {
		ids := e.tagServers(t)
		if len(ids) == 0 {
			v = reachEmpty
			continue
		}
		for _, id := range ids {
			if !e.has(perm, id) {
				return reachDenied
			}
		}
	}
	if len(sp.Tags) == 0 {
		return reachEmpty
	}
	return v
}

// covers is check for a ban that exists: a part of its reach that covers no
// server now (a deleted server, a tag nobody carries) is judged like all
// servers, so nobody reaches beyond their scope through it.
func (e *reachEval) covers(perm rbac.Perm, sp reachSpec) bool {
	switch e.check(perm, sp) {
	case reachOK:
		return true
	case reachEmpty:
		return e.all(perm)
	}
	return false
}

// sees: may the principal list a ban of this reach (bans.view and
// servers.view on at least one of its servers)?
func (e *reachEval) sees(sp reachSpec) bool {
	ids := e.reachIDs(sp)
	if len(ids) == 0 {
		return e.all(rbac.BansView) && e.all(rbac.ServersView)
	}
	for _, id := range ids {
		if e.has(rbac.BansView, id) && e.has(rbac.ServersView, id) {
			return true
		}
	}
	return false
}

// identifiers: may the principal read the identifier values of a ban? They
// need players.view_identifiers on the whole reach and on every server the
// values came from; a ban from before sources were stored, and a source that
// is gone from the fleet, need it on all servers.
func (e *reachEval) identifiers(b *bans.Ban) bool {
	if b.SourcesUnknown {
		return e.all(rbac.PlayersViewIdentifiers)
	}
	if !e.covers(rbac.PlayersViewIdentifiers, specOf(b)) {
		return false
	}
	for _, id := range b.Sources {
		if _, ok := e.tags[id]; !ok {
			if !e.all(rbac.PlayersViewIdentifiers) {
				return false
			}
			continue
		}
		if !e.has(rbac.PlayersViewIdentifiers, id) {
			return false
		}
	}
	return true
}
