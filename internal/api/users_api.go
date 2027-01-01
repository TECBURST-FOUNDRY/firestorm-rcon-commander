// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/audit"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/auth"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
)

// Limits of one request: bindings of a new user, values of a scope.
const (
	maxNewBindings = 20
	maxScopeValues = 100
	maxScopeValue  = 64
)

type bindingBody struct {
	ID        int64      `json:"id"`
	RoleID    string     `json:"roleId"`
	RoleName  string     `json:"roleName"`
	Scope     rbac.Scope `json:"scope"`
	AppliesTo int        `json:"appliesTo"`
	// Unknown are servers that do not exist and tags no server carries.
	Unknown []string `json:"unknown"`
	// Inert: a scoped binding that covers no server now.
	Inert bool `json:"inert"`
	// Managed: the config file owns it (read-only here).
	Managed bool `json:"managed"`
}

type userBody struct {
	ID          string        `json:"id"`
	Username    string        `json:"username"`
	DisplayName string        `json:"displayName"`
	Status      string        `json:"status"`
	Provider    string        `json:"provider"`
	CreatedAt   time.Time     `json:"createdAt"`
	LastLoginAt *time.Time    `json:"lastLoginAt"`
	Bindings    []bindingBody `json:"bindings"`
	// Groups are the provider groups and Discord roles the account holds now
	// (only for readers with rbac.manage); their bindings apply to it.
	Groups        []string    `json:"groups"`
	PendingInvite *inviteInfo `json:"pendingInvite"`
	// TwoFactor: the account has a second factor (TOTP or passkeys); TwoFactorRequired: a role it holds requires one.
	TwoFactor         bool `json:"twoFactor"`
	TwoFactorRequired bool `json:"twoFactorRequired"`
	// TwoFactorLockedUntil: the account reached the cap of wrong TOTP or recovery-code answers (see auth.SecondFactorCap).
	TwoFactorLockedUntil *time.Time `json:"twoFactorLockedUntil"`
}

type inviteInfo struct {
	ExpiresAt time.Time `json:"expiresAt"`
	CreatedBy string    `json:"createdBy"`
}

func (s *Server) bindingBody(b rbac.Binding) bindingBody {
	st := s.d.RBAC.Status(b)
	name := b.RoleID
	if r, ok := s.d.RBAC.Role(b.RoleID); ok {
		name = r.Name
	}
	return bindingBody{ID: b.ID, RoleID: b.RoleID, RoleName: name, Scope: b.Scope, AppliesTo: st.AppliesTo, Unknown: st.Unknown, Inert: st.Inert, Managed: b.Managed}
}

// bindingBodyFor is bindingBody for a reader: the scope values (server ids,
// tags) and what they match name servers the reader may not be allowed to see,
// so only a reader with rbac.manage gets them; others get role and scope kind.
func (s *Server) bindingBodyFor(r *http.Request, b rbac.Binding) bindingBody {
	if s.pr(r).Can(rbac.RBACManage, "", nil) {
		return s.bindingBody(b)
	}
	out := s.bindingBody(b)
	out.Scope, out.AppliesTo, out.Unknown, out.Inert = rbac.Scope{Kind: b.Scope.Kind}, 0, []string{}, false
	return out
}

func (s *Server) userBody(r *http.Request, u auth.UserInfo) userBody {
	out := userBody{ID: u.ID, Username: u.Username, DisplayName: u.DisplayName, Status: u.Status, Provider: u.Provider,
		CreatedAt: u.CreatedAt, Bindings: []bindingBody{}, TwoFactor: s.d.Auth.HasSecondFactor(u.ID), TwoFactorRequired: s.twoFactorRequired(u.ID)}
	if !u.LastLoginAt.IsZero() {
		out.LastLoginAt = &u.LastLoginAt
	}
	if until, ok := s.d.Auth.SecondLock(u.ID); ok {
		out.TwoFactorLockedUntil = &until
	}
	for _, b := range s.d.RBAC.BindingsOf(rbac.UserSubject(u.ID)) {
		out.Bindings = append(out.Bindings, s.bindingBodyFor(r, b))
	}
	out.Groups = []string{}
	if u.Provider != auth.LocalProvider {
		if s.d.RBAC.Principal(u.ID, u.Username).NoAccess() && u.Status == auth.StatusActive {
			out.Status = "waiting" // logged in at a provider, matches no binding
		}
		if s.pr(r).Can(rbac.RBACManage, "", nil) && s.d.IDP != nil {
			out.Groups = append(out.Groups, s.d.IDP.Groups(u.ID)...)
		}
	}
	if u.PendingInvite != nil {
		out.PendingInvite = &inviteInfo{ExpiresAt: u.PendingInvite.ExpiresAt, CreatedBy: u.PendingInvite.CreatedBy}
	}
	return out
}

func (s *Server) userInfo(id string) (auth.UserInfo, bool) {
	list, err := s.d.Auth.ListUsers()
	if err != nil {
		return auth.UserInfo{}, false
	}
	for _, u := range list {
		if u.ID == id {
			return u, true
		}
	}
	return auth.UserInfo{}, false
}

// failAdmin maps the errors of user and role administration to API errors.
func failAdmin(w http.ResponseWriter, err error) {
	var in *rbac.InUseError
	switch {
	case errors.Is(err, auth.ErrUserTaken):
		writeErr(w, 409, "user_taken", nil)
	case errors.Is(err, auth.ErrUsername):
		writeErr(w, 400, "bad_request", map[string]string{"field": "username"})
	case errors.Is(err, auth.ErrWeak), errors.Is(err, auth.ErrTooLong):
		writeErr(w, 400, "bad_request", map[string]string{"field": "password"})
	case errors.Is(err, rbac.ErrDependency):
		writeErr(w, 400, "bad_request", map[string]string{"field": "permissions", "reason": "dependency"})
	case errors.Is(err, rbac.ErrNameTaken):
		writeErr(w, 409, "role_name_taken", nil)
	case errors.Is(err, rbac.ErrBuiltin):
		writeErr(w, 400, "role_builtin", nil)
	case errors.Is(err, rbac.ErrEscalation):
		writeErr(w, 403, "forbidden", map[string]string{"reason": "grant"})
	case errors.Is(err, rbac.ErrLockout):
		writeErr(w, 409, "lockout", nil)
	case errors.Is(err, rbac.ErrGroupSuperAdmin):
		writeErr(w, 409, "group_super_admin", nil)
	case errors.Is(err, rbac.ErrNotFound):
		writeErr(w, 404, "not_found", nil)
	case errors.Is(err, rbac.ErrInvalid):
		writeErr(w, 400, "bad_request", nil)
	case errors.As(err, &in):
		writeErr(w, 409, "role_in_use", map[string]string{"count": fmt.Sprint(len(in.Bindings))})
	default:
		fail(w, err)
	}
}

// checkScope validates and normalises a scope typed by a caller: servers must
// exist (tags may not carry a server yet; the UI shows such a binding as inert).
func (s *Server) checkScope(sc rbac.Scope) (rbac.Scope, error) {
	if len(sc.Servers) > maxScopeValues || len(sc.Tags) > maxScopeValues {
		return sc, rbac.ErrInvalid
	}
	for _, v := range append(append([]string{}, sc.Servers...), sc.Tags...) {
		if len(v) > maxScopeValue {
			return sc, rbac.ErrInvalid
		}
	}
	if sc.Kind == rbac.ScopeServers {
		for _, id := range sc.Servers {
			if _, ok := s.d.Fleet.Get(id); !ok {
				return sc, errInvalidServer
			}
		}
	}
	return sc, nil
}

var errInvalidServer = errors.New("api: scope names an unknown server")

func (s *Server) failScope(w http.ResponseWriter, err error) {
	if errors.Is(err, errInvalidServer) {
		writeErr(w, 400, "invalid_server", map[string]string{"field": "scope"})
		return
	}
	failAdmin(w, err)
}

type bindingInput struct {
	RoleID string     `json:"roleId"`
	Scope  rbac.Scope `json:"scope"`
}

// prepare checks a binding of a request for the subject and returns its normalised scope.
func (s *Server) prepare(p *prin, subject string, in bindingInput) (rbac.Scope, error) {
	sc, err := s.checkScope(in.Scope)
	if err != nil {
		return sc, err
	}
	sc = rbac.NormalizeScope(sc)
	return sc, s.d.RBAC.CheckBinding(p.Principal, subject, in.RoleID, sc)
}

func scopeText(sc rbac.Scope) string {
	switch sc.Kind {
	case rbac.ScopeServers:
		return "servers:" + strings.Join(sc.Servers, ",")
	case rbac.ScopeTags:
		return "tags:" + strings.Join(sc.Tags, ",")
	}
	return sc.Kind
}

// lockAdmin takes adminMu for one change of users, roles or bindings and
// re-derives who acts. The session and the principal were resolved before the
// lock; a request that waited behind another change may belong to an actor that
// lost its rights or was disabled meanwhile (that ends the request context, and
// the grants are read again here). It answers the request itself when it
// returns false; otherwise the caller defers the returned unlock.
func (s *Server) lockAdmin(w http.ResponseWriter, r *http.Request, perm rbac.Perm) (unlock func(), ok bool) {
	s.adminMu.Lock()
	p := s.pr(r)
	u, found, uerr := s.d.Auth.UserByIDErr(p.User.ID)
	if uerr != nil { // the database did not answer: not "the actor is gone"
		s.adminMu.Unlock()
		writeInternal(w, uerr)
		return nil, false
	}
	if r.Context().Err() != nil || !found || u.Disabled {
		s.adminMu.Unlock()
		writeErr(w, 401, "unauthorized", nil)
		return nil, false
	}
	fresh := s.d.RBAC.Principal(u.ID, u.Username)
	if !fresh.Can(perm, "", nil) {
		s.adminMu.Unlock()
		s.denied(r, perm, "")
		writeErr(w, 403, "forbidden", nil)
		return nil, false
	}
	p.Principal, p.User = fresh, u
	return s.adminMu.Unlock, true
}

// inviteGate is the check an invite link passes every time it is looked up or
// used, under adminMu (so no change of users or grants runs in between): the
// account that made it still exists, is enabled, still holds users.manage and
// may still manage the invited account (it holds everything that account's
// bindings grant now). Anything else is "invite invalid", like an unknown token.
func (s *Server) inviteGate(inv auth.Invite, u auth.User) (func(), bool) {
	s.adminMu.Lock()
	if inv.CreatedByID == "" && inv.CreatedBy == auth.HostInviteBy { // made by the operator on the host (-reset-password)
		return s.adminMu.Unlock, true
	}
	creator, ok := s.d.Auth.UserByID(inv.CreatedByID)
	if inv.CreatedByID != "" && ok && !creator.Disabled && creator.ID != u.ID {
		p := s.d.RBAC.Principal(creator.ID, creator.Username)
		if p.Can(rbac.UsersManage, "", nil) && s.d.RBAC.MayManage(p, u.ID) && s.mayGrantAll(p, s.fileBindingsOfUser(u.Username)) {
			return s.adminMu.Unlock, true
		}
	}
	s.adminMu.Unlock()
	return nil, false
}

func (s *Server) listUsers(w http.ResponseWriter, r *http.Request) {
	list, err := s.d.Auth.ListUsers()
	if err != nil {
		fail(w, err)
		return
	}
	out := make([]userBody, 0, len(list))
	for _, u := range list {
		out = append(out, s.userBody(r, u))
	}
	writeJSON(w, 200, out)
}

func (s *Server) getUser(w http.ResponseWriter, r *http.Request) {
	u, ok := s.userInfo(r.PathValue("id"))
	if !ok {
		writeErr(w, 404, "not_found", nil)
		return
	}
	writeJSON(w, 200, s.userBody(r, u))
}

func (s *Server) createUser(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Username    string         `json:"username"`
		DisplayName string         `json:"displayName"`
		Bindings    []bindingInput `json:"bindings"`
	}
	if !decode(w, r, &in) {
		return
	}
	if len(in.Bindings) > maxNewBindings {
		writeErr(w, 400, "bad_request", map[string]string{"field": "bindings"})
		return
	}
	unlock, ok := s.lockAdmin(w, r, rbac.UsersManage)
	if !ok {
		return
	}
	defer unlock()
	if !s.needFresh(w, r) { // creates or widens access: a stolen cookie is not enough, the person checks again
		return
	}
	p := s.pr(r) // the grants as they are now, under the lock
	if !s.mayHandOver(w, r, s.fileBindingsOfUser(in.Username)) {
		return
	}
	if len(in.Bindings) > 0 && !p.Can(rbac.RBACManage, "", nil) { // bindings are rbac.manage's business
		s.denied(r, rbac.RBACManage, "")
		writeErr(w, 403, "forbidden", nil)
		return
	}
	scopes := make([]rbac.Scope, len(in.Bindings))
	for i, b := range in.Bindings {
		sc, err := s.prepare(p, rbac.UserSubject(""), b)
		if err != nil {
			s.failScope(w, err)
			return
		}
		scopes[i] = sc
	}
	u, err := s.d.Auth.CreateInvitedUser(in.Username, in.DisplayName)
	if err != nil {
		failAdmin(w, err)
		return
	}
	s.audit(r, audit.UserCreate, "", u.Username, "") // first, so every later row has its account
	// rollback undoes the account and says so in the audit log, if it is so
	rollback := func() {
		// both steps, whatever the first says: an account that stays keeps its name taken, and a binding without one grants nothing
		logFailed("remove the access of the half-made account "+u.Username, s.d.RBAC.RemoveSubject(rbac.UserSubject(u.ID)))
		if err := s.d.Auth.DeleteUser(u.ID); err != nil {
			logFailed("remove the half-made account "+u.Username, err)
			return
		}
		s.audit(r, audit.UserDelete, "", u.Username, "rolled back: creation failed")
	}
	for i, b := range in.Bindings {
		if _, err := s.d.RBAC.AddBindingBy(p.Principal, b.RoleID, rbac.UserSubject(u.ID), scopes[i]); err != nil {
			rollback()
			failAdmin(w, err)
			return
		}
		s.audit(r, audit.BindingAdd, "", u.Username, b.RoleID+" "+scopeText(scopes[i]))
	}
	tok, inv, err := s.d.Auth.CreateInvite(u.ID, p.User)
	if err != nil {
		rollback()
		fail(w, err)
		return
	}
	s.audit(r, audit.InviteCreate, "", u.Username, "")
	info, _ := s.userInfo(u.ID)
	writeJSON(w, 201, map[string]any{"user": s.userBody(r, info), "invite": map[string]any{"token": tok, "expiresAt": inv.ExpiresAt}})
}

// manageable loads the user of {id} for a change by the caller: 404 if there is
// none, 403 if the caller does not hold what the user's bindings grant.
func (s *Server) manageable(w http.ResponseWriter, r *http.Request) (auth.UserInfo, bool) {
	u, ok := s.userInfo(r.PathValue("id"))
	if !ok {
		writeErr(w, 404, "not_found", nil)
		return u, false
	}
	if !s.d.RBAC.MayManage(s.pr(r).Principal, u.ID) {
		s.denied(r, rbac.UsersManage, "")
		writeErr(w, 403, "forbidden", map[string]string{"reason": "grant"})
		return u, false
	}
	return u, true
}

func (s *Server) patchUser(w http.ResponseWriter, r *http.Request) {
	var in struct {
		DisplayName *string `json:"displayName"`
		Disabled    *bool   `json:"disabled"`
	}
	if !decode(w, r, &in) {
		return
	}
	unlock, ok := s.lockAdmin(w, r, rbac.UsersManage)
	if !ok {
		return
	}
	defer unlock()
	u, ok := s.manageable(w, r)
	if !ok {
		return
	}
	// the whole request is checked before any part is applied
	if in.DisplayName != nil && auth.CheckDisplayName(*in.DisplayName) != nil {
		writeErr(w, 400, "bad_request", map[string]string{"field": "displayName"})
		return
	}
	disabling := in.Disabled != nil && *in.Disabled != u.Disabled
	// disabling an account that is disabled already ends what an earlier, failed call left alive
	finishing := in.Disabled != nil && *in.Disabled && u.Disabled
	if disabling && !*in.Disabled && !s.needFresh(w, r) { // access comes back: a stolen cookie is not enough
		return
	}
	if disabling && *in.Disabled {
		lose, err := s.d.RBAC.WouldLoseSuperAdmin(u.ID)
		if err != nil { // a count that could not be made is not "no lockout"
			writeInternal(w, err)
			return
		}
		if lose {
			writeErr(w, 409, "lockout", nil)
			return
		}
	}
	if in.DisplayName != nil {
		if err := s.d.Auth.Rename(u.ID, *in.DisplayName); err != nil {
			writeErr(w, 400, "bad_request", map[string]string{"field": "displayName"})
			return
		}
		s.audit(r, audit.UserUpdate, "", u.Username, "displayName")
	}
	if disabling {
		if err := s.d.Auth.SetDisabled(u.ID, *in.Disabled); err != nil {
			fail(w, err)
			return
		}
		act := audit.UserEnable
		if *in.Disabled {
			act = audit.UserDisable
		}
		s.audit(r, act, "", u.Username, "")
	}
	if finishing {
		if err := s.d.Auth.SetDisabled(u.ID, true); err != nil {
			fail(w, err)
			return
		}
	}
	info, _ := s.userInfo(u.ID)
	writeJSON(w, 200, s.userBody(r, info))
}

func (s *Server) deleteUser(w http.ResponseWriter, r *http.Request) {
	unlock, ok := s.lockAdmin(w, r, rbac.UsersManage)
	if !ok {
		return
	}
	defer unlock()
	u, ok := s.manageable(w, r)
	if !ok {
		return
	}
	lose, err := s.d.RBAC.WouldLoseSuperAdmin(u.ID)
	if err != nil {
		writeInternal(w, err)
		return
	}
	if lose {
		writeErr(w, 409, "lockout", nil)
		return
	}
	for _, b := range s.d.RBAC.BindingsOf(rbac.UserSubject(u.ID)) { // the file would hand the name to the next account
		if b.Managed {
			writeManaged(w, "binding")
			return
		}
	}
	if err := s.d.RBAC.RemoveSubject(rbac.UserSubject(u.ID)); err != nil {
		fail(w, err)
		return
	}
	if s.d.IDP != nil {
		logFailed("forget the identity of "+u.Username, s.d.IDP.ForgetUser(u.ID))
	}
	if err := s.d.Auth.DeleteUser(u.ID); err != nil {
		fail(w, err)
		return
	}
	s.audit(r, audit.UserDelete, "", u.Username, "")
	w.WriteHeader(204)
}

func (s *Server) inviteUser(w http.ResponseWriter, r *http.Request) {
	unlock, ok := s.lockAdmin(w, r, rbac.UsersManage)
	if !ok {
		return
	}
	defer unlock()
	if !s.needFresh(w, r) { // creates or widens access: a stolen cookie is not enough, the person checks again
		return
	}
	u, ok := s.manageable(w, r)
	if !ok {
		return
	}
	// A link for one's own account would reset its password without the
	// current one, and so turn a stolen session into the account. People change
	// their own password through the password change.
	if u.ID == s.pr(r).User.ID {
		writeErr(w, 403, "forbidden", map[string]string{"reason": "self"})
		return
	}
	if u.Disabled {
		writeErr(w, 409, "user_disabled", nil)
		return
	}
	tok, inv, err := s.d.Auth.CreateInvite(u.ID, s.pr(r).User)
	if err != nil {
		fail(w, err)
		return
	}
	s.audit(r, audit.InviteCreate, "", u.Username, "")
	writeJSON(w, 201, map[string]any{"token": tok, "expiresAt": inv.ExpiresAt})
}

func (s *Server) revokeInvite(w http.ResponseWriter, r *http.Request) {
	unlock, ok := s.lockAdmin(w, r, rbac.UsersManage)
	if !ok {
		return
	}
	defer unlock()
	u, ok := s.manageable(w, r)
	if !ok {
		return
	}
	// the link on one's own account may be the host's way back in (-reset-password): whoever holds the account must
	// not be able to take it away
	if u.ID == s.pr(r).User.ID {
		writeErr(w, 403, "forbidden", map[string]string{"reason": "self"})
		return
	}
	if err := s.d.Auth.RevokeInvites(u.ID); err != nil {
		fail(w, err)
		return
	}
	s.audit(r, audit.InviteRevoke, "", u.Username, "")
	w.WriteHeader(204)
}

func (s *Server) addBinding(w http.ResponseWriter, r *http.Request) {
	var in bindingInput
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
	u, ok := s.manageable(w, r) // the target may not hold more than the actor does
	if !ok {
		return
	}
	sc, err := s.prepare(s.pr(r), rbac.UserSubject(u.ID), in)
	if err != nil {
		s.failScope(w, err)
		return
	}
	b, err := s.d.RBAC.AddBindingBy(s.pr(r).Principal, in.RoleID, rbac.UserSubject(u.ID), sc)
	if err != nil {
		failAdmin(w, err)
		return
	}
	logFailed("mark "+u.Username+" as granted", s.d.Auth.MarkGranted(u.ID))
	s.audit(r, audit.BindingAdd, "", u.Username, in.RoleID+" "+scopeText(sc))
	writeJSON(w, 201, s.bindingBody(b))
}

func (s *Server) removeBinding(w http.ResponseWriter, r *http.Request) {
	var id int64
	if _, err := fmt.Sscanf(r.PathValue("id"), "%d", &id); err != nil {
		writeErr(w, 404, "not_found", nil)
		return
	}
	unlock, ok := s.lockAdmin(w, r, rbac.RBACManage)
	if !ok {
		return
	}
	defer unlock()
	b, ok := s.d.RBAC.Binding(id)
	if !ok {
		writeErr(w, 404, "not_found", nil)
		return
	}
	if b.Managed {
		writeManaged(w, "binding")
		return
	}
	if err := s.d.RBAC.RemoveBindingBy(s.pr(r).Principal, id); err != nil {
		failAdmin(w, err)
		return
	}
	target := b.Subject
	if uid, ok := strings.CutPrefix(b.Subject, "user:"); ok {
		if u, ok := s.d.Auth.UserByID(uid); ok {
			target = u.Username
		}
	}
	s.audit(r, audit.BindingRemove, "", target, b.RoleID+" "+scopeText(b.Scope))
	w.WriteHeader(204)
}
