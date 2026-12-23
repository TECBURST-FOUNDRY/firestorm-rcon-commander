// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package rbac

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/textsafe"
)

// Errors of the checked changes.
var (
	ErrBuiltin    = errors.New("rbac: built-in role")
	ErrNameTaken  = errors.New("rbac: role name taken")
	ErrDependency = errors.New("rbac: permission needs another")
	// ErrEscalation: the actor would grant what it does not hold itself.
	ErrEscalation = errors.New("rbac: cannot grant more than you hold")
	// ErrGroupSuperAdmin: a role with every Super admin permission would be held through a group: whoever controls the
	// group at the provider could make itself a permanent direct Super admin.
	ErrGroupSuperAdmin = errors.New("rbac: a role with every Super admin permission cannot be bound to a group")
	// ErrLockout: the change would leave no active scope-all Super admin, or
	// take the actor's own rbac.manage.
	ErrLockout = errors.New("rbac: would lock everyone out")
)

// InUseError says which bindings keep a role from being deleted.
type InUseError struct{ Bindings []Binding }

func (e *InUseError) Error() string { return fmt.Sprintf("rbac: role bound %d times", len(e.Bindings)) }

// MaxRoleName is the longest role name in characters.
const MaxRoleName = 64

func isBuiltin(id string) bool {
	return id == RoleViewer || id == RoleModerator || id == RoleAdmin || id == RoleSuperAdmin
}

// normalizePerms drops duplicates, orders by catalogue and checks that every
// permission is known and its dependency is in the set.
func normalizePerms(in []Perm) ([]Perm, error) {
	have := map[Perm]bool{}
	for _, p := range in {
		if !Known(p) {
			return nil, fmt.Errorf("%w: permission %s", ErrInvalid, p)
		}
		have[p] = true
	}
	out := []Perm{}
	for _, i := range Catalogue {
		if have[i.Perm] {
			if req := Requires(i.Perm); req != "" && !have[req] {
				return nil, fmt.Errorf("%w: %s needs %s", ErrDependency, i.Perm, req)
			}
			out = append(out, i.Perm)
		}
	}
	return out, nil
}

func (s *Service) nameTaken(name, exceptID string) bool {
	for _, r := range s.Roles() {
		if r.ID != exceptID && strings.EqualFold(r.Name, name) {
			return true
		}
	}
	return false
}

func validRoleName(n string) bool {
	return n != "" && utf8.RuneCountInString(n) <= MaxRoleName && textsafe.Plain(n)
}

// holdsEverywhere: the actor holds perm on every server (a global one:
// globally). A role's content is not scoped, so this is the ceiling for what an
// editor may put into a role.
func (s *Service) holdsEverywhere(actor *Principal, perm Perm) bool {
	return s.All(actor, perm)
}

// CreateRole makes a custom role. The actor must hold every permission of it
// (nil actor: no check, for set-up code and tests).
func (s *Service) CreateRole(actor *Principal, name string, perms []Perm) (Role, error) {
	return s.CreateRoleWith(actor, name, perms, false)
}

// CreateRoleWith is CreateRole with the two-factor requirement set in the same insert. The requirement is checked
// before anything is written: a role that holds every Super admin permission takes it only from an actor with a
// direct all-scope Super admin binding, and a refusal refuses the whole creation (second review, minors 6 and 7).
func (s *Service) CreateRoleWith(actor *Principal, name string, perms []Perm, requireTwoFactor bool) (Role, error) {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	name = strings.TrimSpace(name)
	if !validRoleName(name) {
		return Role{}, ErrInvalid
	}
	ps, err := normalizePerms(perms)
	if err != nil {
		return Role{}, err
	}
	if s.nameTaken(name, "") {
		return Role{}, ErrNameTaken
	}
	if actor != nil {
		for _, p := range ps {
			if !s.holdsEverywhere(actor, p) {
				return Role{}, ErrEscalation
			}
		}
	}
	if actor != nil && requireTwoFactor && s.holdsAllSuperAdmin(ps) && !actor.holdsDirectSuperAdmin() {
		return Role{}, ErrEscalation
	}
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return Role{}, err
	}
	r := Role{ID: "r_" + hex.EncodeToString(b[:]), Name: name, Perms: ps, RequireTwoFactor: requireTwoFactor}
	raw, _ := json.Marshal(ps)
	flag := 0
	if requireTwoFactor {
		flag = 1
	}
	if err := s.staleErr(); err != nil {
		return Role{}, err
	}
	if _, err := s.db.DB.Exec(`INSERT INTO roles(id,name,permissions,created_at,require_two_factor) VALUES(?,?,?,?,?)`, r.ID, name, string(raw), store.Time(time.Now()), flag); err != nil {
		if store.IsUnique(err) {
			return Role{}, ErrNameTaken
		}
		return Role{}, s.unknownOutcome(err, nil, nil)
	}
	if err := s.load(); err != nil {
		s.MarkStale()
		return r, err
	}
	return r, nil
}

func (s *Service) snapshot() ([]Binding, map[string]Role) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	roles := make(map[string]Role, len(s.roles))
	for k, v := range s.roles {
		roles[k] = v
	}
	return append([]Binding(nil), s.bindings...), roles
}

func (s *Service) active(userID string) (bool, error) {
	if s.ActiveErr != nil {
		return s.ActiveErr(userID)
	}
	return s.Active == nil || s.Active(userID), nil
}

// superAdmins counts the active users with a Super admin binding (it only
// exists with scope all) other than skipUser. The error is a lookup the database
// did not answer: the count is then unknown, never 0.
func (s *Service) superAdmins(bs []Binding, skipUser string) (int, error) {
	seen := map[string]bool{}
	for _, b := range bs {
		id, ok := strings.CutPrefix(b.Subject, "user:")
		if !ok || b.RoleID != RoleSuperAdmin || b.Scope.Kind != ScopeAll || id == skipUser || seen[id] {
			continue
		}
		act, err := s.active(id)
		if err != nil {
			return 0, err
		}
		if act {
			seen[id] = true
		}
	}
	return len(seen), nil
}

// WouldLoseSuperAdmin reports whether disabling or deleting a user removes the
// last active scope-all Super admin. An error means it could not be told: the caller refuses.
func (s *Service) WouldLoseSuperAdmin(userID string) (bool, error) {
	bs, _ := s.snapshot()
	return s.wouldLose(bs, userID)
}

func (s *Service) wouldLose(bs []Binding, skipUser string) (bool, error) {
	all, err := s.superAdmins(bs, "")
	if err != nil || all == 0 {
		return false, err
	}
	left, err := s.superAdmins(bs, skipUser)
	return left == 0, err
}

// WouldLoseSuperAdminIf reports whether the last active scope-all Super admin
// would go if every user for whom skip is true stopped being able to log in
// (a provider is disabled or deleted, local login is switched off). An error means it could not be told.
func (s *Service) WouldLoseSuperAdminIf(skip func(userID string) (bool, error)) (bool, error) {
	bs, _ := s.snapshot()
	all, err := s.superAdmins(bs, "")
	if err != nil || all == 0 {
		return false, err
	}
	seen := map[string]bool{}
	for _, b := range bs {
		id, ok := strings.CutPrefix(b.Subject, "user:")
		if !ok || b.RoleID != RoleSuperAdmin || b.Scope.Kind != ScopeAll {
			continue
		}
		sk, err := skip(id)
		if err != nil {
			return false, err
		}
		if sk {
			continue
		}
		act, err := s.active(id)
		if err != nil {
			return false, err
		}
		if act {
			seen[id] = true
		}
	}
	return len(seen) == 0, nil
}

// SuperAdmins counts the active users with a scope-all Super admin binding (0 when the database did not answer;
// SuperAdminsErr tells the two apart).
func (s *Service) SuperAdmins() int {
	n, _ := s.SuperAdminsErr()
	return n
}

// SuperAdminsErr is SuperAdmins with the database error.
func (s *Service) SuperAdminsErr() (int, error) {
	bs, _ := s.snapshot()
	return s.superAdmins(bs, "")
}

// GroupBindings returns the bindings of the given group subjects.
func (s *Service) GroupBindings(groups []string) []Binding {
	var out []Binding
	for _, g := range groups {
		out = append(out, s.BindingsOf(g)...)
	}
	return out
}

// PrincipalOf resolves the grants of a set of bindings (a test login shows
// what a group set would get).
func (s *Service) PrincipalOf(bs []Binding) *Principal { return NewPrincipal("", "", bs, s.Role) }

func (s *Service) principalOf(actor *Principal, bs []Binding, roles map[string]Role) *Principal {
	subjects := map[string]bool{UserSubject(actor.UserID): true}
	if s.Groups != nil {
		for _, g := range s.Groups(actor.UserID) {
			subjects[g] = true
		}
	}
	var mine []Binding
	for _, b := range bs {
		if subjects[b.Subject] {
			mine = append(mine, b)
		}
	}
	return NewPrincipal(actor.UserID, actor.Username, mine, func(id string) (Role, bool) { r, ok := roles[id]; return r, ok })
}

// lockout checks the state after a change against the state before.
func (s *Service) lockout(actor *Principal, before, after []Binding, rolesBefore, rolesAfter map[string]Role) error {
	// an unknown count refuses the change: a count made of failed lookups would read as 0 and let the last Super
	// admin go
	nb, err := s.superAdmins(before, "")
	if err != nil {
		return err
	}
	if nb > 0 {
		na, err := s.superAdmins(after, "")
		if err != nil {
			return err
		}
		if na == 0 {
			return ErrLockout
		}
	}
	if actor != nil && s.principalOf(actor, before, rolesBefore).Can(RBACManage, "", nil) && !s.principalOf(actor, after, rolesAfter).Can(RBACManage, "", nil) {
		return ErrLockout
	}
	return nil
}

// UpdateRole renames a custom role and/or replaces its permissions (nil = keep).
// The actor must hold every permission it adds. Users bound to the role lose
// their sessions (the existing OnChange).
func (s *Service) UpdateRole(actor *Principal, id string, name *string, perms []Perm) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	if isBuiltin(id) {
		return ErrBuiltin
	}
	if err := s.load(); err != nil { // see freshHolders
		return err
	}
	bs, roles := s.snapshot()
	old, ok := roles[id]
	if !ok {
		return ErrNotFound
	}
	next := old
	grows := false
	groupBound, directBound := false, false
	for _, b := range bs {
		if b.RoleID == id {
			groupBound = groupBound || IsGroupSubject(b.Subject)
			directBound = directBound || !IsGroupSubject(b.Subject)
		}
	}
	// growing a role that is bound to people directly is a direct grant: group-derived permissions do not count
	holder := actor
	if directBound {
		holder = actor.directOnly()
	}
	if name != nil {
		n := strings.TrimSpace(*name)
		if !validRoleName(n) {
			return ErrInvalid
		}
		if s.nameTaken(n, id) {
			return ErrNameTaken
		}
		// a rename changes what a name in the config file stands for: the actor needs everything the role grants
		if n != old.Name && actor != nil {
			for _, p := range old.Perms {
				if !s.holdsEverywhere(holder, p) {
					return ErrEscalation
				}
			}
		}
		next.Name = n
	}
	if perms != nil {
		ps, err := normalizePerms(perms)
		if err != nil {
			return err
		}
		had := map[Perm]bool{}
		for _, p := range old.Perms {
			had[p] = true
		}
		nowHas := map[Perm]bool{}
		for _, p := range ps {
			nowHas[p] = true
			if !had[p] {
				grows = true
				if actor != nil && !s.holdsEverywhere(holder, p) {
					return ErrEscalation
				}
			}
		}
		// what the actor could not grant it may not take away either (as with
		// RemoveBindingBy): else an editor could demote every holder of a role
		for _, p := range old.Perms {
			if !nowHas[p] && actor != nil && !s.holdsEverywhere(holder, p) {
				return ErrEscalation
			}
		}
		next.Perms = ps
		if groupBound && s.holdsAllSuperAdmin(ps) {
			return ErrGroupSuperAdmin
		}
	}
	if next.Name == old.Name && !PermsGrow(old.Perms, next.Perms) && !PermsGrow(next.Perms, old.Perms) {
		return nil // nothing changes: no write, and the holders keep their sessions
	}
	after := make(map[string]Role, len(roles))
	for k, v := range roles {
		after[k] = v
	}
	after[id] = next
	if err := s.lockout(actor, bs, bs, roles, after); err != nil {
		return err
	}
	if err := s.staleErr(); err != nil {
		return err
	}
	raw, _ := json.Marshal(next.Perms)
	if grows { // before the write: a link made for less access must never open more
		if err := s.grew(subjectsOf(bs, id)); err != nil {
			return err
		}
	}
	if _, err := s.db.DB.Exec(`UPDATE roles SET name=?, permissions=? WHERE id=?`, next.Name, string(raw), id); err != nil {
		if store.IsUnique(err) {
			return ErrNameTaken
		}
		return s.unknownOutcome(err, nil, nil, subjectsOf(bs, id)...)
	}
	cut := next
	cut.Managed, cut.Builtin = roles[id].Managed, roles[id].Builtin
	if err := s.reloadAfterWrite(nil, nil, map[string]Role{id: cut}); err != nil {
		s.changed(subjectsOf(bs, id))
		return err
	}
	s.changed(subjectsOf(bs, id))
	return nil
}

func subjectsOf(bs []Binding, roleID string) []string {
	var out []string
	for _, b := range bs {
		if b.RoleID == roleID {
			out = append(out, b.Subject)
		}
	}
	return out
}

// BindingsOfRole lists the bindings that use a role.
func (s *Service) BindingsOfRole(id string) []Binding {
	bs, _ := s.snapshot()
	var out []Binding
	for _, b := range bs {
		if b.RoleID == id {
			out = append(out, b)
		}
	}
	return out
}

// freshHolders: the checked changes that look at who holds a role (delete, permissions, two-factor requirement) read
// the roles and bindings from the database first, under the lock. A recovery command of the command line is another
// process: it ends API tokens and removes their bindings behind this one's back, and a binding of a token that no
// longer lives must not stop the deletion of its role, nor need a restart to be forgotten.
// DeleteRole, UpdateRole and SetRequireTwoFactor call s.load() for it.

// DeleteRole removes a custom role that no binding uses.
func (s *Service) DeleteRole(actor *Principal, id string) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	if isBuiltin(id) {
		return ErrBuiltin
	}
	// a binding of a token that no longer lives (expired, revoked by a version that left the binding behind, gone) holds
	// no role: it goes first, in this lock, so that the check below counts the holders that are left
	dead, err := s.removeDeadTokenBindings(id)
	if err != nil {
		return err
	}
	if err := s.load(); err != nil { // see freshHolders
		return err
	}
	role, ok := s.Role(id)
	if len(dead) > 0 && s.OnDeadTokenBindings != nil {
		s.OnDeadTokenBindings(role, dead)
	}
	if !ok {
		return ErrNotFound
	}
	if bs := s.BindingsOfRole(id); len(bs) > 0 {
		return &InUseError{Bindings: bs}
	}
	if _, err := s.db.DB.Exec(`DELETE FROM roles WHERE id=?`, id); err != nil {
		return s.unknownOutcome(err, nil, []string{id}) // treated as deleted
	}
	return s.reloadAfterWrite(nil, []string{id}, nil)
}

// removeDeadTokenBindings deletes the bindings of this role whose token is missing, revoked or expired, and returns
// them (subject and scope kind only). The caller holds wmu.
func (s *Service) removeDeadTokenBindings(roleID string) ([]Binding, error) {
	tx, err := s.db.DB.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	rows, err := tx.Query(`SELECT id, subject, scope_kind FROM bindings WHERE role_id=? AND subject LIKE 'token:%' AND NOT EXISTS
		(SELECT 1 FROM api_tokens t WHERE 'token:'||t.id=bindings.subject AND t.revoked_at IS NULL AND t.expires_at>?)`, roleID, store.Time(time.Now()))
	if err != nil {
		return nil, err
	}
	var gone []Binding
	for rows.Next() {
		var b Binding
		b.RoleID = roleID
		if err := rows.Scan(&b.ID, &b.Subject, &b.Scope.Kind); err != nil {
			rows.Close()
			return nil, err
		}
		gone = append(gone, b)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	for _, b := range gone {
		if _, err := tx.Exec(`DELETE FROM bindings WHERE id=?`, b.ID); err != nil {
			return nil, err
		}
	}
	return gone, tx.Commit()
}

// mayGrant is the ceiling for a binding: the actor holds every permission of
// the role over everything the scope covers. A servers scope is fixed, so the
// actor needs the permission on each of those servers. A tags scope grows with
// the fleet (every server that carries the tag later), so for each tag the
// actor needs the permission through a grant that covers the tag itself: scope
// all, or a tags scope that contains it. A servers grant that happens to cover
// today's servers of that tag does not count.
func (s *Service) mayGrant(actor *Principal, r Role, sc Scope) bool {
	for _, perm := range r.Perms {
		if IsGlobal(perm) {
			if !actor.Can(perm, "", nil) {
				return false
			}
			continue
		}
		everywhere := s.holdsEverywhere(actor, perm)
		switch sc.Kind {
		case ScopeAll:
			if !everywhere {
				return false
			}
		case ScopeServers:
			for _, id := range sc.Servers {
				tags, ok := s.Tags(id)
				if (!ok && !everywhere) || (ok && !actor.Can(perm, id, tags)) {
					return false
				}
			}
		case ScopeTags:
			for _, tag := range sc.Tags {
				if !actor.holdsForTag(perm, tag) {
					return false
				}
			}
		}
	}
	return true
}

// CheckBinding says whether the actor may make this binding of the subject: the role exists, the scope is
// valid (Super admin only with scope all) and the actor holds everything the role grants over that scope.
// A direct binding (subject is a user) is checked against what the actor holds through direct bindings only:
// what comes from a group or a Discord role never authorises it, and Super admin needs a direct Super admin
// binding with scope all. A group binding may rely on everything the actor holds.
func (s *Service) CheckBinding(actor *Principal, subject, roleID string, sc Scope) error {
	r, ok := s.Role(roleID)
	if !ok {
		return ErrInvalid
	}
	return s.CheckBindingRole(actor, subject, r, sc)
}

// CheckBindingRole is CheckBinding for a role value (the config apply checks roles it is about to write).
func (s *Service) CheckBindingRole(actor *Principal, subject string, r Role, sc Scope) error {
	if !validScope(sc) || (r.ID == RoleSuperAdmin && sc.Kind != ScopeAll) {
		return ErrInvalid
	}
	if actor == nil {
		return nil
	}
	return s.bindingCeiling(actor, subject, r, sc)
}

// bindingCeiling is the grant ceiling of CheckBindingRole without the check that the binding is well formed: what
// the actor must hold to make, or to manage, a binding that exists.
func (s *Service) bindingCeiling(actor *Principal, subject string, r Role, sc Scope) error {
	if !IsGroupSubject(subject) {
		if r.ID == RoleSuperAdmin && !actor.holdsDirectSuperAdmin() {
			return ErrEscalation
		}
		actor = actor.directOnly()
	}
	if !s.mayGrant(actor, r, sc) {
		return ErrEscalation
	}
	return nil
}

// MayManage reports whether the actor may reset, disable, delete or rename a user: every binding of that
// account must pass the same check as making it (CheckBindingRole). A direct binding of the target counts only
// against what the actor holds through its own direct bindings, so rights that come from a provider group never
// manage an account with a direct grant, and a Super admin only a direct Super admin. A binding the target holds
// through a group may rely on everything the actor holds.
func (s *Service) MayManage(actor *Principal, userID string) bool {
	for _, b := range s.EffectiveBindings(userID) {
		r, ok := s.Role(b.RoleID)
		if !ok {
			continue
		}
		// a stored binding is judged by the ceiling alone, whatever its scope looks like (a well-formed check would
		// make an odd row unmanageable, the Super admin's included)
		if actor == nil || s.bindingCeiling(actor, b.Subject, r, b.Scope) != nil {
			return false
		}
	}
	return true
}

// AddBindingBy is AddBinding for an actor: it may only grant what it holds.
func (s *Service) AddBindingBy(actor *Principal, roleID, subject string, sc Scope) (Binding, error) {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	sc = NormalizeScope(sc)
	if err := s.CheckBinding(actor, subject, roleID, sc); err != nil {
		return Binding{}, err
	}
	return s.AddBinding(roleID, subject, sc)
}

// NormalizeScope removes duplicates and empty values.
func NormalizeScope(sc Scope) Scope {
	dedupe := func(in []string) []string {
		seen := map[string]bool{}
		out := []string{}
		for _, v := range in {
			if v = strings.TrimSpace(v); v != "" && !seen[v] {
				seen[v] = true
				out = append(out, v)
			}
		}
		return out
	}
	sc.Servers, sc.Tags = dedupe(sc.Servers), dedupe(sc.Tags)
	if sc.Kind != ScopeServers {
		sc.Servers = nil
	}
	if sc.Kind != ScopeTags {
		sc.Tags = nil
	}
	return sc
}

// Binding returns one binding.
func (s *Service) Binding(id int64) (Binding, bool) {
	bs, _ := s.snapshot()
	for _, b := range bs {
		if b.ID == id {
			return b, true
		}
	}
	return Binding{}, false
}

// RemoveBindingBy is RemoveBinding with the lockout rules.
func (s *Service) RemoveBindingBy(actor *Principal, id int64) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	bs, roles := s.snapshot()
	var after []Binding
	var gone Binding
	found := false
	for _, b := range bs {
		if b.ID == id {
			found, gone = true, b
			continue
		}
		after = append(after, b)
	}
	if !found {
		return ErrNotFound
	}
	if err := s.lockout(actor, bs, after, roles, roles); err != nil {
		return err
	}
	// what the actor could not grant it may not take away either: the ceiling of making and managing a binding, so
	// group rights cannot strip an account's direct binding to manage the bare account afterwards
	if r, ok := roles[gone.RoleID]; ok && actor != nil && s.bindingCeiling(actor, gone.Subject, r, gone.Scope) != nil {
		return ErrEscalation
	}
	// and the account may not hold more than the actor may manage: a binding is not taken from someone who keeps
	// stronger ones (the same rule as the routes that reset, disable or delete the account)
	if actor != nil {
		owner := ""
		if u, ok := strings.CutPrefix(gone.Subject, "user:"); ok {
			owner = u
		}
		if t, ok := strings.CutPrefix(gone.Subject, TokenPrefix); ok && s.TokenOwner != nil {
			// an API token: its owner is the account that loses access (a service token has none)
			var err error
			if owner, err = s.TokenOwner(t); err != nil {
				return err
			}
		}
		if owner != "" && !s.MayManage(actor, owner) {
			return ErrEscalation
		}
	}
	return s.RemoveBinding(id)
}

// RemoveSubject deletes every binding of a subject (a deleted user). The
// caller has checked WouldLoseSuperAdmin.
func (s *Service) RemoveSubject(subject string) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	var gone []int64
	bs, _ := s.snapshot()
	for _, b := range bs {
		if b.Subject == subject {
			gone = append(gone, b.ID)
		}
	}
	if _, err := s.db.DB.Exec(`DELETE FROM bindings WHERE subject=?`, subject); err != nil {
		return s.unknownOutcome(err, gone, nil, subject) // treated as deleted
	}
	err := s.reloadAfterWrite(gone, nil, nil)
	s.changed([]string{subject})
	return err
}

// Reload re-reads roles and bindings (after a change made behind the
// service's back, such as the first-run setup). It takes the lock of the checked changes: a read that started before
// a change must not replace the snapshot after it.
func (s *Service) Reload() error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	return s.load()
}

// ReloadHeld is Reload for a caller that holds the lock already (WithLock): the config apply re-reads after its
// commit.
func (s *Service) ReloadHeld() error { return s.load() }

// Bindings lists every binding.
func (s *Service) Bindings() []Binding {
	bs, _ := s.snapshot()
	return bs
}

// BindingStatus tells what a binding does against the live fleet.
type BindingStatus struct {
	AppliesTo int
	// Unknown are server ids that do not exist and tags no server carries.
	Unknown []string
	// Inert: a scoped binding that covers no server now.
	Inert bool
}

// Preview counts the servers a scope covers now.
func (s *Service) Preview(sc Scope) int {
	n := 0
	for _, r := range s.servers() {
		if sc.Covers(r.ID, r.Tags) {
			n++
		}
	}
	return n
}

// Status describes a binding against the live fleet.
func (s *Service) Status(b Binding) BindingStatus {
	st := BindingStatus{AppliesTo: s.Preview(b.Scope), Unknown: []string{}}
	refs := s.servers()
	switch b.Scope.Kind {
	case ScopeServers:
		for _, id := range b.Scope.Servers {
			found := false
			for _, r := range refs {
				found = found || r.ID == id
			}
			if !found {
				st.Unknown = append(st.Unknown, id)
			}
		}
	case ScopeTags:
		for _, tag := range b.Scope.Tags {
			if s.Preview(Scope{Kind: ScopeTags, Tags: []string{tag}}) == 0 {
				st.Unknown = append(st.Unknown, tag)
			}
		}
	}
	st.Inert = b.Scope.Kind != ScopeAll && st.AppliesTo == 0
	return st
}

// Why a permission is denied.
const (
	ReasonNoGrant          = "no_grant"
	ReasonOutsideScope     = "outside_scope"
	ReasonGlobalNeedsAll   = "global_needs_all"
	ReasonNeedsIdentifiers = "needs_identifiers"
	ReasonNeedsLogView     = "needs_log_view"
	ReasonUnknownServer    = "unknown_server"
	ReasonUnknownPerm      = "unknown_permission"
)

// Via is a binding that grants a permission.
type Via struct {
	BindingID int64
	RoleID    string
	Scope     Scope
}

// Decision is the answer of Explain.
type Decision struct {
	Perm    Perm
	Allowed bool
	Via     []Via
	Reason  string // when denied
}

// Explain answers "may p do perm on this server, and which bindings decide".
// A global-only permission ignores the server.
func (s *Service) Explain(p *Principal, perm Perm, serverID string) Decision {
	d := Decision{Perm: perm, Via: []Via{}}
	if !Known(perm) {
		d.Reason = ReasonUnknownPerm
		return d
	}
	var tags []string
	if !IsGlobal(perm) {
		var ok bool
		if tags, ok = s.Tags(serverID); !ok {
			d.Reason = ReasonUnknownServer
			return d
		}
	}
	return p.explain(perm, serverID, tags)
}

// explain is the account of a decision for a person's grants; like holdsForTag it ignores the token rules, and is only
// reached with person principals (review of PR #54, minor 11).
func (p *Principal) explain(perm Perm, serverID string, tags []string) Decision {
	d := Decision{Perm: perm, Via: []Via{}}
	global := IsGlobal(perm)
	var holds, elsewhere bool
	for _, g := range p.grants {
		if !g.Perms[perm] {
			continue
		}
		covers := g.Scope.Covers(serverID, tags)
		if global {
			covers = g.Scope.Kind == ScopeAll
		}
		if covers {
			holds = true
			d.Via = append(d.Via, Via{g.ID, g.Role, g.Scope})
		} else {
			elsewhere = true
		}
	}
	if req := Requires(perm); holds && req != "" && !p.Can(req, serverID, tags) {
		d.Via, d.Reason = []Via{}, ReasonNeedsIdentifiers
		if req == LogView {
			d.Reason = ReasonNeedsLogView
		}
		return d
	}
	switch {
	case holds:
		d.Allowed = true
	case elsewhere && global:
		d.Reason = ReasonGlobalNeedsAll
	case elsewhere:
		d.Reason = ReasonOutsideScope
	default:
		d.Reason = ReasonNoGrant
	}
	return d
}

// holdsAllSuperAdmin says whether a permission set contains every permission of the built-in Super admin: such a
// role is Super admin in all but name, and a group (whose members the provider decides) must never hold it.
func (s *Service) holdsAllSuperAdmin(perms []Perm) bool {
	super, ok := s.Role(RoleSuperAdmin)
	if !ok {
		return false
	}
	have := map[Perm]bool{}
	for _, p := range perms {
		have[p] = true
	}
	for _, p := range super.Perms {
		if !have[p] {
			return false
		}
	}
	return true
}

// MayGrantProvider says whether the actor could make every group binding that belongs to a provider (the grant
// ceiling of each: a change of the provider's identity settings changes who holds those groups).
func (s *Service) MayGrantProvider(actor *Principal, providerID string) bool {
	for _, b := range s.Bindings() {
		if prov, ok := SubjectProvider(b.Subject); ok && prov == providerID && s.CheckBinding(actor, b.Subject, b.RoleID, b.Scope) != nil {
			return false
		}
	}
	return true
}

// HasProviderBindings says whether any group binding belongs to the provider.
func (s *Service) HasProviderBindings(providerID string) bool {
	for _, b := range s.Bindings() {
		if prov, ok := SubjectProvider(b.Subject); ok && prov == providerID {
			return true
		}
	}
	return false
}

// PermsGrow says whether next holds a permission that old does not.
func PermsGrow(old, next []Perm) bool {
	had := map[Perm]bool{}
	for _, p := range old {
		had[p] = true
	}
	for _, p := range next {
		if !had[p] {
			return true
		}
	}
	return false
}

// MayManageAll says whether the actor may manage every one of these accounts (true for none).
func (s *Service) MayManageAll(actor *Principal, userIDs []string) bool {
	for _, id := range userIDs {
		if !s.MayManage(actor, id) {
			return false
		}
	}
	return true
}
