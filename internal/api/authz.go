// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"net/http"
	"sort"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/audit"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/auth"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/boundedmap"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
)

// scopeSrc says where a route's server scope comes from.
type scopeSrc string

const (
	// scopeNone: no server; the permission is global-only (or none is needed).
	scopeNone scopeSrc = "none"
	// scopePath: the server id is the path value {id}; 404 without
	// servers.view on it, 403 without the permission.
	scopePath scopeSrc = "path"
	// scopeBody: the request body names the servers (ban reach, session); the
	// route needs the permission on at least one server and the handler
	// checks every server of the reach.
	scopeBody scopeSrc = "body"
	// scopeFiltered: a list or stream; needs the permission on at least one
	// server and returns only what the principal may see.
	scopeFiltered scopeSrc = "filtered"
	// scopeBan: {id} is a ban id; the handler checks the whole reach.
	scopeBan scopeSrc = "ban"
	// scopeAny: needs the permission on at least one server.
	scopeAny scopeSrc = "any"
)

// decl is the declaration every route carries: its permission and where its
// server scope comes from. Public routes need no session; Session routes
// need one but no permission (they act on the user's own account).
type decl struct {
	Perm    rbac.Perm
	Scope   scopeSrc
	Public  bool
	Session bool
	// Enrol: the route may be used by an enrolment-only session (a login that must still enrol a second factor).
	Enrol bool
	// Token: a session route that an API token may use too; every other session route answers a token 403.
	Token bool
	// Note says what the handler checks beyond the route-level permission
	// (fields of a PATCH, the action of an action request).
	Note string
}

// routeDecl is a registered route with its declaration.
type routeDecl struct {
	Pattern string
	decl
}

// route registers a handler with its declaration; it is the only way to add
// a route (a test fails on any other registration).
func (s *Server) route(pattern string, d decl, h http.HandlerFunc) {
	switch {
	case d.Public, d.Session:
		if d.Perm != "" {
			panic("api: route " + pattern + ": public/session routes carry no permission")
		}
	case d.Perm == "" || !rbac.Known(d.Perm):
		panic("api: route " + pattern + ": missing or unknown permission")
	case rbac.IsGlobal(d.Perm) && d.Scope != scopeNone:
		panic("api: route " + pattern + ": a global-only permission has no server scope")
	case !rbac.IsGlobal(d.Perm) && d.Scope == scopeNone:
		panic("api: route " + pattern + ": a scopable permission needs a scope source")
	}
	s.decls = append(s.decls, routeDecl{pattern, d})
	if d.Public {
		s.public[pattern] = true
	}
	if d.Enrol && !d.Session {
		panic("api: route " + pattern + ": only session routes can be open to enrolment-only sessions")
	}
	s.mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		if !d.Public {
			p := s.pr(r)
			if p == nil {
				writeErr(w, 401, "unauthorized", nil)
				return
			}
			if p.Stage == auth.StageEnrol && !d.Enrol {
				writeErr(w, 403, "two_factor_required", nil)
				return
			}
			if p.Token != nil && d.Session && !d.Token {
				writeErr(w, 403, "forbidden", map[string]string{"reason": "token"})
				return
			}
		}
		if !d.Public && !d.Session && !s.authorizeRoute(w, r, d) {
			return
		}
		h(w, r)
	})
}

// Routes returns the declarations of every registered route.
func (s *Server) Routes() []routeDecl { return s.decls }

// authorizeRoute applies the route-level check; it writes the error itself.
func (s *Server) authorizeRoute(w http.ResponseWriter, r *http.Request, d decl) bool {
	p := s.pr(r)
	if p == nil {
		writeErr(w, 401, "unauthorized", nil)
		return false
	}
	switch d.Scope {
	case scopeNone:
		if !p.Can(d.Perm, "", nil) {
			s.denied(r, d.Perm, "")
			writeErr(w, 403, "forbidden", nil)
			return false
		}
	case scopePath:
		id := r.PathValue("id")
		if _, ok := s.d.Fleet.Get(id); !ok || !s.d.RBAC.Can(p.Principal, rbac.ServersView, id) {
			writeErr(w, 404, "not_found", nil)
			return false
		}
		if !s.d.RBAC.Can(p.Principal, d.Perm, id) {
			s.denied(r, d.Perm, id)
			writeErr(w, 403, "forbidden", nil)
			return false
		}
	default: // body, filtered, ban, any
		if !s.d.RBAC.Any(p.Principal, d.Perm) {
			s.denied(r, d.Perm, "")
			writeErr(w, 403, "forbidden", nil)
			return false
		}
	}
	return true
}

func (s *Server) denied(r *http.Request, perm rbac.Perm, serverID string) {
	if r.Method == http.MethodGet {
		return // reads are not worth a row; a probe by writes is
	}
	// one row per account, server and surface (the route) in ten minutes: a logged-in account cannot fill the log by
	// repeating a refused write; a refused write on another surface still gets its row
	if s.auditSeen(r, audit.AccessDenied, serverID, r.Method+" "+r.Pattern) {
		return
	}
	s.audit(r, audit.AccessDenied, serverID, r.Method+" "+r.URL.Path, string(perm))
}

// auditRepeat is the time within which the same refused write or opened page of an account is written once.
const auditRepeat = 10 * time.Minute

// maxAuditSeen bounds the table of rows written lately (the oldest go first).
const maxAuditSeen = 20000

// auditSeen says whether a row of this action, account, server and surface was written within auditRepeat; if not it
// notes one now, so the caller writes it.
func (s *Server) auditSeen(r *http.Request, action, serverID, surface string) bool {
	actor := ""
	if p := s.pr(r); p != nil {
		actor = p.User.ID
	}
	key := action + "\x00" + actor + "\x00" + serverID + "\x00" + surface
	now := s.now()
	s.auditSeenMu.Lock()
	defer s.auditSeenMu.Unlock()
	if s.auditSeenAt == nil {
		s.auditSeenAt = boundedmap.New[struct{}](maxAuditSeen, auditRepeat)
	}
	if _, ok := s.auditSeenAt.Get(key, now); ok {
		return true
	}
	s.auditSeenAt.Put(key, now)
	return false
}

// prin is the authenticated principal of a request.
type prin struct {
	*rbac.Principal
	User auth.User
	// Stage is the stage of the session (auth.StageEnrol: only enrolment of a second factor is allowed).
	Stage string
	// Actor is the name written to the audit log and the moderation log: the user name, or for a token its name and
	// owner.
	Actor string
	// Token is set when the request was authenticated by an API token (then User is the token, not a person).
	Token *auth.Token
}

type prinKey struct{}

func (s *Server) pr(r *http.Request) *prin {
	p, _ := r.Context().Value(prinKey{}).(*prin)
	return p
}

// actor is the name written to the audit log and the moderation log.
func (s *Server) actor(r *http.Request) string {
	if p := s.pr(r); p != nil {
		return p.Actor
	}
	return ""
}

func (s *Server) audit(r *http.Request, action, serverID, target, detail string) {
	e := audit.Entry{Action: action, ServerID: serverID, Target: target, Detail: detail}
	if p := s.pr(r); p != nil {
		e.ActorID, e.Actor = p.User.ID, p.Actor
	}
	s.d.Audit.Add(e)
}

// can evaluates perm for the request's principal on a server.
func (s *Server) can(r *http.Request, perm rbac.Perm, serverID string) bool {
	return s.d.RBAC.Can(s.pr(r).Principal, perm, serverID)
}

// seesIdentifiers: may the principal see IP, HWID, UUID and SteamID of this server's players?
func (s *Server) seesIdentifiers(r *http.Request, serverID string) bool {
	return s.can(r, rbac.PlayersViewIdentifiers, serverID)
}

// visible returns the ids of the servers the principal may see.
func (s *Server) visible(r *http.Request) map[string]bool {
	out := map[string]bool{}
	for _, id := range s.d.RBAC.ServersWith(s.pr(r).Principal, rbac.ServersView) {
		out[id] = true
	}
	return out
}

func (s *Server) openedIdentifiers(r *http.Request, serverID, surface string) {
	if s.auditSeen(r, audit.IdentifiersOpen, serverID, surface) { // once per account, server and surface in ten minutes
		return
	}
	s.audit(r, audit.IdentifiersOpen, serverID, surface, "")
}

// meBody is the answer of GET /api/auth/me.
type meBody struct {
	User              string   `json:"user"`
	UserID            string   `json:"userId"`
	DisplayName       string   `json:"displayName"`
	InitialPassword   bool     `json:"initialPassword"`
	GlobalPermissions []string `json:"globalPermissions"`
	// AllPermissions are the scopable permissions held on every server (a
	// scope-all grant): what creating a server checks.
	AllPermissions []string            `json:"allPermissions"`
	Servers        map[string][]string `json:"servers"`
	Ban            banReachBody        `json:"ban"`
	// Provider is the login provider of the account ("local" for a password
	// account); Waiting says it holds no grant at all ("No access yet").
	Provider string `json:"provider"`
	Waiting  bool   `json:"waiting"`
	// Stage is "enrol" for a login that must still enrol a second factor (it can do nothing else); TwoFactor says
	// the account has one; TwoFactorRequired that a role requires it; BreakGlass that the account is the break-glass
	// admin (exempt, but two-factor is strongly suggested); Token that the request came with an API token.
	Stage             string `json:"stage"`
	TwoFactor         bool   `json:"twoFactor"`
	TwoFactorRequired bool   `json:"twoFactorRequired"`
	BreakGlass        bool   `json:"breakGlass"`
	Token             bool   `json:"token"`
	// ChatModeration says the chat moderation has a page for this account: it is switched on, or flagged messages still wait
	// for a decision (a verdict goes out even when it is off). Only for accounts that may review chat messages somewhere or
	// manage the settings; false for everybody else and when the feature is not there.
	ChatModeration bool `json:"chatModeration"`
}

// banReachBody tells the UI what ban reach the principal may offer.
type banReachBody struct {
	All  bool       `json:"all"`
	Tags []tagCount `json:"tags"`
	// Typed is where the account may also type identifier values (it needs
	// players.view_identifiers on the whole reach as well); everywhere else it
	// bans by history session or live player. A server reach is decided by the
	// permissions of that server in Servers.
	Typed typedReach `json:"typed"`
}

type typedReach struct {
	All  bool     `json:"all"`
	Tags []string `json:"tags"`
}

type tagCount struct {
	Tag     string `json:"tag"`
	Servers int    `json:"servers"`
}

func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	p := s.pr(r)
	body := meBody{User: p.User.Username, UserID: p.User.ID, DisplayName: p.User.DisplayName,
		InitialPassword:   p.User.Username == auth.AdminUsername && s.d.Auth.InitialPassword(),
		GlobalPermissions: []string{}, AllPermissions: []string{}, Servers: map[string][]string{}, Ban: banReachBody{Tags: []tagCount{}, Typed: typedReach{Tags: []string{}}}}
	body.Stage, body.Token = p.Stage, p.Token != nil
	if p.Token != nil {
		body.Provider = "token"
	} else {
		body.Provider, _ = s.d.Auth.ProviderOf(p.User.ID)
		body.TwoFactor = s.d.Auth.HasSecondFactor(p.User.ID)
		body.TwoFactorRequired = s.twoFactorRequired(p.User.ID)
		body.BreakGlass = s.d.Auth.IsBreakGlass(p.User.ID)
	}
	body.Waiting = body.Provider != auth.LocalProvider && body.Provider != "token" && p.NoAccess() && p.Stage != auth.StageEnrol
	for _, i := range rbac.Catalogue {
		if i.Global && p.Can(i.Perm, "", nil) {
			body.GlobalPermissions = append(body.GlobalPermissions, string(i.Perm))
		}
	}
	for _, i := range rbac.Catalogue {
		if !i.Global && s.d.RBAC.All(p.Principal, i.Perm) {
			body.AllPermissions = append(body.AllPermissions, string(i.Perm))
		}
	}
	refs := s.d.RBAC.Servers()
	byTag := map[string][]string{}
	for _, ref := range refs {
		for _, t := range ref.Tags {
			byTag[t] = append(byTag[t], ref.ID)
		}
		if !p.Can(rbac.ServersView, ref.ID, ref.Tags) {
			continue
		}
		perms := []string{}
		for _, i := range rbac.Catalogue {
			if !i.Global && p.Can(i.Perm, ref.ID, ref.Tags) {
				perms = append(perms, string(i.Perm))
			}
		}
		body.Servers[ref.ID] = perms
	}
	if s.d.Chat != nil && p.Stage != auth.StageEnrol {
		var servers []string // nil: every server (who manages the settings)
		manage := p.Can(rbac.SettingsManage, "", nil)
		if !manage {
			servers = s.chatServers(r)
		}
		if manage || len(servers) > 0 {
			var err error
			if body.ChatModeration, err = s.d.Chat.PageVisibleIn(servers); err != nil {
				writeInternal(w, err)
				return
			}
		}
	}
	body.Ban.All = s.d.RBAC.All(p.Principal, rbac.PlayersBan)
	body.Ban.Typed.All = body.Ban.All && s.d.RBAC.All(p.Principal, rbac.PlayersViewIdentifiers)
	tags := make([]string, 0, len(byTag))
	for t := range byTag {
		tags = append(tags, t)
	}
	sort.Strings(tags)
	for _, t := range tags {
		ok, typed := true, true
		for _, id := range byTag[t] {
			if !s.d.RBAC.Can(p.Principal, rbac.PlayersBan, id) {
				ok = false
				break
			}
			typed = typed && s.d.RBAC.Can(p.Principal, rbac.PlayersViewIdentifiers, id)
		}
		if ok {
			body.Ban.Tags = append(body.Ban.Tags, tagCount{t, len(byTag[t])})
			if typed {
				body.Ban.Typed.Tags = append(body.Ban.Typed.Tags, t)
			}
		}
	}
	writeJSON(w, 200, body)
}
