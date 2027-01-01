// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"errors"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/audit"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/auth"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
)

// maxTokenBindings is the most bindings one token is made with.
const maxTokenBindings = 10

type tokenBody struct {
	ID         string        `json:"id"`
	Name       string        `json:"name"`
	Service    bool          `json:"service"`
	OwnerID    string        `json:"ownerId"`
	Owner      string        `json:"owner"`
	CreatedBy  string        `json:"createdBy"`
	CreatedAt  time.Time     `json:"createdAt"`
	ExpiresAt  time.Time     `json:"expiresAt"`
	LastUsedAt *time.Time    `json:"lastUsedAt"`
	RevokedAt  *time.Time    `json:"revokedAt"`
	Status     string        `json:"status"` // live, expired or revoked
	Bindings   []bindingBody `json:"bindings"`
}

func (s *Server) tokenBody(r *http.Request, t auth.Token) tokenBody {
	out := tokenBody{ID: t.ID, Name: t.Name, Service: t.OwnerID == "", OwnerID: t.OwnerID, CreatedBy: t.CreatedBy,
		CreatedAt: t.CreatedAt, ExpiresAt: t.ExpiresAt, Bindings: []bindingBody{}}
	if t.OwnerID != "" {
		out.Owner = t.OwnerID
		if u, ok := s.d.Auth.UserByID(t.OwnerID); ok {
			out.Owner = u.Username
		}
	}
	if !t.LastUsedAt.IsZero() {
		l := t.LastUsedAt
		out.LastUsedAt = &l
	}
	switch {
	case !t.RevokedAt.IsZero():
		rv := t.RevokedAt
		out.RevokedAt, out.Status = &rv, "revoked"
	case !t.Live(s.now()):
		out.Status = "expired"
	default:
		out.Status = "live"
	}
	p := s.pr(r)
	for _, b := range s.d.RBAC.BindingsOf(rbac.TokenSubject(t.ID)) {
		if t.OwnerID == p.User.ID || p.Can(rbac.RBACManage, "", nil) {
			out.Bindings = append(out.Bindings, s.bindingBody(b))
		} else {
			out.Bindings = append(out.Bindings, s.bindingBodyFor(r, b))
		}
	}
	return out
}

// mayRevokeToken: the owner; rbac.manage for a service token; auth.manage (API tokens of others) for any.
func (s *Server) mayRevokeToken(p *prin, t auth.Token) bool {
	return t.OwnerID == p.User.ID || p.Can(rbac.AuthManage, "", nil) || t.OwnerID == "" && p.Can(rbac.RBACManage, "", nil)
}

// GET /api/tokens: the caller's own tokens, the service tokens for rbac.manage, every token for auth.manage
func (s *Server) listTokens(w http.ResponseWriter, r *http.Request) {
	p := s.pr(r)
	out := []tokenBody{}
	all, err := s.d.Auth.Tokens("", true)
	if err != nil {
		writeInternal(w, err)
		return
	}
	for _, t := range all {
		if s.mayRevokeToken(p, t) {
			out = append(out, s.tokenBody(r, t))
		}
	}
	writeJSON(w, 200, out)
}

// lockUser takes adminMu for a change that needs no permission but a live account (tokens of one's own).
func (s *Server) lockUser(w http.ResponseWriter, r *http.Request) (func(), bool) {
	s.adminMu.Lock()
	p := s.pr(r)
	u, found, err := s.d.Auth.UserByIDErr(p.User.ID)
	if err != nil {
		s.adminMu.Unlock()
		writeInternal(w, err)
		return nil, false
	}
	if r.Context().Err() != nil || !found || u.Disabled {
		s.adminMu.Unlock()
		writeErr(w, 401, "unauthorized", nil)
		return nil, false
	}
	p.Principal, p.User = s.d.RBAC.Principal(u.ID, u.Username), u
	return s.adminMu.Unlock, true
}

// POST /api/tokens {name, expiresInDays?, service?, bindings: [{roleId, scope}]} -> 201, with the secret (shown once)
func (s *Server) createToken(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name          string         `json:"name"`
		ExpiresInDays int            `json:"expiresInDays"`
		Service       bool           `json:"service"`
		Bindings      []bindingInput `json:"bindings"`
	}
	if !decode(w, r, &in) {
		return
	}
	if len(in.Bindings) == 0 || len(in.Bindings) > maxTokenBindings {
		writeErr(w, 400, "bad_request", map[string]string{"field": "bindings"})
		return
	}
	if in.ExpiresInDays < 0 || in.ExpiresInDays > int(auth.TokenMaxTTL/(24*time.Hour)) {
		writeErr(w, 400, "bad_request", map[string]string{"field": "expiresInDays"})
		return
	}
	if !s.needFresh(w, r) { // every kind of account: a provider login is fresh for FreshTTL, then it must log in again
		return
	}
	unlock, ok := s.lockUser(w, r)
	if !ok {
		return
	}
	defer unlock()
	p := s.pr(r)
	// the credentials this request relies on: the token is made only while its session lives and the hash is unchanged
	// (CreateTokenWhile)
	hash, err := s.d.Auth.PasswordHashOf(p.User.ID)
	if err != nil {
		writeInternal(w, err)
		return
	}
	if in.Service && !p.Can(rbac.RBACManage, "", nil) {
		s.denied(r, rbac.RBACManage, "")
		writeErr(w, 403, "forbidden", nil)
		return
	}
	if p.NoAccess() {
		writeErr(w, 403, "forbidden", nil)
		return
	}
	// every binding is checked before anything is made: the ceiling (a direct grant, judged by what the creator holds
	// directly) and the roles no token may hold
	if !s.seesAllServers(r) {
		// a server id that does not exist and one the caller may not see answer alike, before anything else about the
		// bindings (an unknown role, a role no token may hold, a grant too wide) can differ between them: the form
		// tells nothing about servers the caller has no access to
		vis := s.visible(r)
		for _, b := range in.Bindings {
			if b.Scope.Kind != rbac.ScopeServers {
				continue
			}
			for _, id := range b.Scope.Servers {
				if !vis[id] {
					writeErr(w, 403, "forbidden", map[string]string{"reason": "grant"})
					return
				}
			}
		}
	}
	scopes := make([]rbac.Scope, len(in.Bindings))
	for i, b := range in.Bindings {
		if role, ok := s.d.RBAC.Role(b.RoleID); ok && rbac.TokenForbidden(role) {
			writeErr(w, 409, "token_role", nil)
			return
		}
		sc, err := s.prepare(p, rbac.TokenSubject(""), b)
		if err != nil {
			s.failScope(w, err)
			return
		}
		scopes[i] = sc
	}
	owner := p.User.ID
	if in.Service {
		owner = ""
	}
	t, secret, err := s.d.Auth.CreateTokenWhile(in.Name, owner, p.User.ID, time.Duration(in.ExpiresInDays)*24*time.Hour, token(r), hash)
	switch {
	case errors.Is(err, auth.ErrInvalid):
		// no token was made. The session is gone (a password change from another browser, a reset, a disabled account):
		// the person is logged out. The session lives but the password hash changed (the same session changed it in
		// another tab): the person stays logged in and asks again.
		if s.d.Auth.Valid(token(r)) {
			writeErr(w, 409, "conflict", map[string]string{"reason": "credentials_changed"})
			return
		}
		writeErr(w, 401, "unauthorized", nil)
		return
	case errors.Is(err, auth.ErrTokenName):
		writeErr(w, 400, "bad_request", map[string]string{"field": "name"})
		return
	case errors.Is(err, auth.ErrTokenCap):
		writeErr(w, 409, "too_many_tokens", nil)
		return
	case err != nil:
		fail(w, err)
		return
	}
	for i, b := range in.Bindings {
		if _, err := s.d.RBAC.AddBindingBy(p.Principal, b.RoleID, t.Subject(), scopes[i]); err != nil {
			logFailed("remove the half-made token "+t.ID, s.dropToken(t.ID)) // nothing half-made stays
			failAdmin(w, err)
			return
		}
	}
	// the owner may have been reset (by the command line, another process) while the bindings were made: a token that
	// no longer lives must not keep them, and is not reported as made
	if now, found, err := s.d.Auth.TokenByID(t.ID); err != nil || !found || !now.Live(s.now()) {
		derr := s.dropToken(t.ID)
		if err != nil {
			writeInternal(w, err)
		} else if derr != nil {
			writeInternal(w, derr)
		} else {
			writeErr(w, 401, "unauthorized", nil)
		}
		return
	}
	detail := "id " + t.ID + ", expires " + t.ExpiresAt.Format("2006-01-02")
	if in.Service {
		detail += ", service account"
	}
	s.audit(r, audit.TokenCreate, "", t.Name, detail)
	body := s.tokenBody(r, t)
	writeJSON(w, 201, map[string]any{"token": secret, "info": body})
}

// dropToken revokes a token and removes its bindings.
func (s *Server) dropToken(id string) error {
	_, err := s.d.Auth.RevokeToken(id)
	if rerr := s.d.RBAC.RemoveSubject(rbac.TokenSubject(id)); err == nil {
		err = rerr
	}
	return err
}

// DELETE /api/tokens/{id}
func (s *Server) revokeToken(w http.ResponseWriter, r *http.Request) {
	p := s.pr(r)
	t, ok, err := s.d.Auth.TokenByID(r.PathValue("id"))
	if err != nil {
		writeInternal(w, err)
		return
	}
	if !ok || !s.mayRevokeToken(p, t) {
		writeErr(w, 404, "not_found", nil) // a token of someone else is not confirmed
		return
	}
	if !t.RevokedAt.IsZero() {
		writeErr(w, 404, "not_found", nil)
		return
	}
	if err := s.dropToken(t.ID); err != nil { // the token may still be live: never say it is revoked
		writeInternal(w, err)
		return
	}
	s.audit(r, audit.TokenRevoke, "", t.Name, "id "+t.ID)
	w.WriteHeader(204)
}

// GET /api/tokens/options: what a token form may offer the caller: the roles no token is barred from and whose
// permissions the caller holds somewhere, and the servers and tags the caller can see. The server still checks the
// grant ceiling when the token is made; this only keeps the form short and shows no more than the caller already sees.
func (s *Server) tokenOptions(w http.ResponseWriter, r *http.Request) {
	p := s.pr(r)
	vis := s.visible(r)
	type srv struct {
		ID   string   `json:"id"`
		Name string   `json:"name"`
		Tags []string `json:"tags"`
	}
	servers, counts := []srv{}, map[string]int{}
	for _, sum := range s.d.Fleet.List() {
		if !vis[sum.ID] {
			continue
		}
		tags := sum.Tags
		if tags == nil {
			tags = []string{}
		}
		servers = append(servers, srv{sum.ID, sum.Name, tags})
		for _, t := range tags {
			counts[t]++
		}
	}
	tags := []map[string]any{}
	names := make([]string, 0, len(counts))
	for t := range counts {
		names = append(names, t)
	}
	sort.Strings(names)
	for _, t := range names {
		tags = append(tags, map[string]any{"tag": t, "servers": counts[t]})
	}
	roles := []roleBody{}
	for _, t := range append(rbac.Templates(), s.customRoles()...) {
		if rbac.TokenForbidden(t) {
			continue
		}
		ok := true
		for _, perm := range t.Perms {
			if !s.d.RBAC.Any(p.Principal, perm) {
				ok = false
			}
		}
		if ok {
			rb := roleBody{ID: t.ID, Name: t.Name, Builtin: t.Builtin, Permissions: []string{}, Bindings: []roleBinding{}}
			for _, perm := range t.Perms {
				rb.Permissions = append(rb.Permissions, string(perm))
			}
			roles = append(roles, rb)
		}
	}
	writeJSON(w, 200, map[string]any{"roles": roles, "servers": servers, "tags": tags, "users": []any{}})
}

func (s *Server) customRoles() []rbac.Role {
	var out []rbac.Role
	for _, role := range s.d.RBAC.Roles() {
		if !role.Builtin {
			out = append(out, role)
		}
	}
	sort.Slice(out, func(a, b int) bool { return strings.ToLower(out[a].Name) < strings.ToLower(out[b].Name) })
	return out
}

// seesAllServers says whether the caller may see every server of the fleet.
func (s *Server) seesAllServers(r *http.Request) bool {
	vis := s.visible(r)
	for _, sum := range s.d.Fleet.List() {
		if !vis[sum.ID] {
			return false
		}
	}
	return true
}
