// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package rbac

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
)

// keyBuiltin2FA is the setting that holds the ids of the built-in roles that require two-factor login (built-in
// roles have no row in the roles table).
const keyBuiltin2FA = "builtin_require_2fa"

// builtin2FA reads that setting. broken says that its value cannot be read: every built-in role then counts as one that
// requires two factors, and the program runs. err is the database not answering.
func (s *Service) builtin2FA() (ids []string, broken, err error) {
	raw, found, err := s.db.SettingErr(keyBuiltin2FA)
	if err != nil {
		return nil, nil, err
	}
	broken = store.ReadJSON(raw, &ids)
	if found && broken == nil && ids == nil { // "" and null are never written
		broken = fmt.Errorf("%w: %q is no list", store.ErrBroken, raw)
	}
	if broken != nil {
		ids = nil
		for _, r := range Templates() {
			ids = append(ids, r.ID)
		}
	}
	return ids, broken, nil
}

// TokenPrefix starts the subject of an API token.
const TokenPrefix = "token:"

// tokenForbidden are the permissions no API token ever holds, whatever its bindings say: they manage accounts, roles
// and login, which only a person at a session may do (Super admin is refused as a role for tokens as well).
var tokenForbidden = map[Perm]bool{UsersManage: true, RBACManage: true, AuthManage: true}

// TokenForbidden says whether a role holds a permission that no token may have (or is Super admin): such a role
// cannot be bound to a token.
func TokenForbidden(r Role) bool {
	if r.ID == RoleSuperAdmin {
		return true
	}
	for _, p := range r.Perms {
		if tokenForbidden[p] {
			return true
		}
	}
	return false
}

// TokenSubject is the subject of an API token.
func TokenSubject(id string) string { return TokenPrefix + id }

// TokenPrincipal is the principal of an API token: the bindings of its subject (never Super admin), without the
// permissions of tokenForbidden, limited by the owner's direct authority when a user owns it.
func (s *Service) TokenPrincipal(id, name, ownerID string) *Principal {
	var bs []Binding
	for _, b := range s.BindingsOf(TokenSubject(id)) {
		if b.RoleID != RoleSuperAdmin {
			bs = append(bs, b)
		}
	}
	p := NewPrincipal(TokenSubject(id), name, bs, s.Role)
	p.token = true
	if ownerID != "" {
		p.limit = s.Principal(ownerID, "").directOnly()
	}
	return p
}

// RequiresTwoFactor says whether a role the user holds (directly or through a group) requires two-factor login.
func (s *Service) RequiresTwoFactor(userID string) bool {
	for _, b := range s.EffectiveBindings(userID) {
		if r, ok := s.Role(b.RoleID); ok && r.RequireTwoFactor {
			return true
		}
	}
	return false
}

// SetRequireTwoFactor switches the requirement of a role (built-in or custom), in either direction. Switching it
// off lowers the security of every holder; switching it on ends their sessions and sends the ones without a factor to
// enrolment, and stops their tokens. So the actor must pass the grant ceiling for every binding of the role, as when
// removing permissions from it, and on the Super admin role, or any role that holds every Super admin permission,
// only an actor with a direct all-scope Super admin binding may change it (review of PR #54, I3). The same holds
// for any role a Super admin holds, and the actor must be able to manage (MayManage, the rule of addBinding) every
// account that holds the role directly, including the owners of tokens bound to it (second review, R2-I1): else a
// role editor could force enrolment on, or switch off the requirement of, an account it could not even bind the
// role to. Holders' sessions end, so the change takes hold at their next login.
func (s *Service) SetRequireTwoFactor(actor *Principal, id string, on bool) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	if err := s.load(); err != nil { // see freshHolders
		return err
	}
	bs, roles := s.snapshot()
	old, ok := roles[id]
	if !ok {
		return ErrNotFound
	}
	if actor != nil {
		if (id == RoleSuperAdmin || s.holdsAllSuperAdmin(old.Perms)) && !actor.holdsDirectSuperAdmin() {
			return ErrEscalation
		}
		may, err := s.mayChangeHolders(actor, bs, id)
		if err != nil { // an owner that could not be looked up is not "a service token": refuse
			return err
		}
		if !may {
			return ErrEscalation
		}
		for _, b := range bs {
			if b.RoleID != id {
				continue
			}
			holder := actor
			if !IsGroupSubject(b.Subject) {
				holder = actor.directOnly()
			}
			if !s.mayGrant(holder, old, b.Scope) {
				return ErrEscalation
			}
		}
	}
	var list []string
	var broken error
	if isBuiltin(id) {
		var err error
		if list, broken, err = s.builtin2FA(); err != nil {
			return err
		}
	}
	if old.RequireTwoFactor == on && broken == nil { // a broken list is written anew: all built-in roles, but for this change
		return nil
	}
	if isBuiltin(id) {
		out := []string{}
		for _, b := range list {
			if b != id {
				out = append(out, b)
			}
		}
		if on {
			out = append(out, id)
		}
		raw, _ := json.Marshal(out)
		if err := s.db.SetSetting(keyBuiltin2FA, string(raw)); err != nil {
			return s.unknownOutcome(err, nil, nil)
		}
	} else {
		v := 0
		if on {
			v = 1
		}
		if _, err := s.db.DB.Exec(`UPDATE roles SET require_two_factor=? WHERE id=?`, v, id); err != nil {
			return s.unknownOutcome(err, nil, nil)
		}
	}
	if err := s.load(); err != nil {
		s.MarkStale(subjectsOf(bs, id)...)
		return err
	}
	s.changed(subjectsOf(bs, id))
	return nil
}

// mayChangeHolders says whether the actor may change the two-factor requirement of a role with respect to the
// accounts that hold it directly (and the owners of tokens bound to it): it must be able to manage each of them, and
// a Super admin among them needs a direct all-scope Super admin binding of the actor.
//
// The owner of a token is looked up in the database: a lookup that fails is an error, never an empty owner (which
// would skip the token like a service token).
func (s *Service) mayChangeHolders(actor *Principal, bs []Binding, roleID string) (bool, error) {
	seen := map[string]bool{}
	for _, b := range bs {
		if b.RoleID != roleID || IsGroupSubject(b.Subject) {
			continue
		}
		uid := ""
		if t, ok := strings.CutPrefix(b.Subject, TokenPrefix); ok {
			if s.TokenOwner != nil {
				var err error
				if uid, err = s.TokenOwner(t); err != nil {
					return false, err
				}
			}
		} else if u, ok := strings.CutPrefix(b.Subject, "user:"); ok {
			uid = u
		}
		if uid == "" || seen[uid] {
			continue
		}
		seen[uid] = true
		if s.holdsSuperAdmin(uid) && !actor.holdsDirectSuperAdmin() {
			return false, nil
		}
		if !s.MayManage(actor, uid) {
			return false, nil
		}
	}
	return true, nil
}

// holdsSuperAdmin says whether a user holds the Super admin role, or a role with every Super admin permission.
func (s *Service) holdsSuperAdmin(userID string) bool {
	for _, b := range s.EffectiveBindings(userID) {
		if r, ok := s.Role(b.RoleID); ok && (r.ID == RoleSuperAdmin || s.holdsAllSuperAdmin(r.Perms)) {
			return true
		}
	}
	return false
}
