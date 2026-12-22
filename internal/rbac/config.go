// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package rbac

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"log"
	"strings"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
)

// ManagedConfig is the owner recorded on objects that the config file defines (internal/config). Objects made in
// the UI have no owner ("").
const ManagedConfig = "config"

// WithLock runs fn with the lock of the checked changes held: the config apply writes roles and bindings behind the
// service's back (one SQL transaction) and must not interleave with a UI change or its lockout check.
func (s *Service) WithLock(fn func() error) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	return fn()
}

// Snapshot returns the bindings and roles as they are now.
func (s *Service) Snapshot() ([]Binding, map[string]Role) { return s.snapshot() }

// ApplyCommittedRemovals cuts the in-memory state back to what the database holds after a change that was committed
// but could not be re-read: the bindings are dropped, the roles deleted, and the roles that were updated take their
// new (committed) definition. It never adds a binding or a role, so memory never grants more than was committed.
func (s *Service) ApplyCommittedRemovals(bindingIDs []int64, deletedRoles []string, updated map[string]Role) {
	for id, r := range updated {
		r.Managed = true // the config file owns what it wrote
		updated[id] = r
	}
	s.cutToCommitted(bindingIDs, deletedRoles, updated)
}

// cutToCommitted is ApplyCommittedRemovals without the config file's ownership mark: the roles keep their owner.
func (s *Service) cutToCommitted(bindingIDs []int64, deletedRoles []string, updated map[string]Role) {
	gone := map[int64]bool{}
	for _, id := range bindingIDs {
		gone[id] = true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	bs := make([]Binding, 0, len(s.bindings))
	for _, b := range s.bindings {
		if !gone[b.ID] {
			bs = append(bs, b)
		}
	}
	s.bindings = bs
	roles := make(map[string]Role, len(s.roles))
	for id, r := range s.roles {
		roles[id] = r
	}
	for _, id := range deletedRoles {
		delete(roles, id)
	}
	for id, r := range updated {
		if old, ok := roles[id]; ok {
			r.Builtin, r.Managed = old.Builtin, r.Managed || old.Managed
			roles[id] = r
		}
	}
	s.roles = roles
}

// Notify ends the sessions and streams of the users the subjects stand for (and, when access may have grown,
// revokes what was prepared under the old access); the config apply calls it after its transaction.
func (s *Service) Notify(subjects []string, grew bool) {
	if grew {
		if err := s.grew(subjects); err != nil {
			log.Printf("rbac: could not revoke the invites of users whose access grew: %v", err)
		}
	}
	s.changed(subjects)
}

// NormalizePerms drops duplicates, orders by catalogue and checks that every permission is known and its
// dependency is in the set.
func NormalizePerms(in []Perm) ([]Perm, error) { return normalizePerms(in) }

// ValidRoleName says whether a role name is acceptable.
func ValidRoleName(n string) bool { return validRoleName(n) }

// ConfigRoleID is the id of a role the config file creates: stable for its name, so a reload finds it again.
func ConfigRoleID(name string) string {
	sum := sha256.Sum256([]byte("config-role:" + strings.ToLower(name)))
	return "c_" + hex.EncodeToString(sum[:8])
}

// HoldsAllSuperAdmin says whether a permission set contains every permission of the Super admin role.
func (s *Service) HoldsAllSuperAdmin(perms []Perm) bool { return s.holdsAllSuperAdmin(perms) }

// CountSuperAdmins counts the users with a Super admin binding of scope all (direct user subjects only) for whom
// active says they can log in.
//
// The error is a lookup the database did not answer; the count is then unknown, never 0.
func CountSuperAdmins(bs []Binding, active func(userID string) (bool, error)) (int, error) {
	seen := map[string]bool{}
	for _, b := range bs {
		id, ok := strings.CutPrefix(b.Subject, "user:")
		if !ok || b.RoleID != RoleSuperAdmin || b.Scope.Kind != ScopeAll || seen[id] {
			continue
		}
		if active != nil {
			act, err := active(id)
			if err != nil {
				return 0, err
			}
			if !act {
				continue
			}
		}
		seen[id] = true
	}
	return len(seen), nil
}

// ScopeValues is the JSON stored for a scope's servers or tags.
func ScopeValues(sc Scope) string {
	vals := []string{}
	switch sc.Kind {
	case ScopeServers:
		vals = sc.Servers
	case ScopeTags:
		vals = sc.Tags
	}
	raw, _ := json.Marshal(vals)
	return string(raw)
}

// InsertRoleTx writes a custom role in a transaction (caller holds WithLock and calls Reload after the commit).
func InsertRoleTx(tx *sql.Tx, r Role, owner string) error {
	raw, _ := json.Marshal(r.Perms)
	flag := 0
	if r.RequireTwoFactor {
		flag = 1
	}
	_, err := tx.Exec(`INSERT INTO roles(id,name,permissions,created_at,require_two_factor,managed_by) VALUES(?,?,?,?,?,?)`,
		r.ID, r.Name, string(raw), store.Time(time.Now()), flag, owner)
	return err
}

// UpdateRoleTx replaces name, permissions and the two-factor flag of a custom role and sets its owner.
func UpdateRoleTx(tx *sql.Tx, r Role, owner string) error {
	raw, _ := json.Marshal(r.Perms)
	flag := 0
	if r.RequireTwoFactor {
		flag = 1
	}
	_, err := tx.Exec(`UPDATE roles SET name=?,permissions=?,require_two_factor=?,managed_by=? WHERE id=?`, r.Name, string(raw), flag, owner, r.ID)
	return err
}

// DeleteRoleTx removes a custom role.
func DeleteRoleTx(tx *sql.Tx, id string) error {
	_, err := tx.Exec(`DELETE FROM roles WHERE id=?`, id)
	return err
}

// InsertBindingTx writes a binding in a transaction and returns its id.
func InsertBindingTx(tx *sql.Tx, roleID, subject string, sc Scope, owner string) (int64, error) {
	return store.InsertID(tx, `INSERT INTO bindings(role_id,subject,scope_kind,scope_values,created_at,managed_by) VALUES(?,?,?,?,?,?)`,
		roleID, subject, sc.Kind, ScopeValues(sc), store.Time(time.Now()), owner)
}

// DeleteBindingTx removes a binding.
func DeleteBindingTx(tx *sql.Tx, id int64) error {
	_, err := tx.Exec(`DELETE FROM bindings WHERE id=?`, id)
	return err
}

// SetBindingOwnerTx changes the owner of a binding (adopt).
func SetBindingOwnerTx(tx *sql.Tx, id int64, owner string) error {
	_, err := tx.Exec(`UPDATE bindings SET managed_by=? WHERE id=?`, owner, id)
	return err
}

// RoleManaged says whether the config file owns the role.
func (s *Service) RoleManaged(id string) bool {
	r, ok := s.Role(id)
	return ok && r.Managed
}

// BindingManaged says whether the config file owns the binding.
func (s *Service) BindingManaged(id int64) bool {
	b, ok := s.Binding(id)
	return ok && b.Managed
}

// DirectOnly is the principal as it stands through direct bindings only.
func (p *Principal) DirectOnly() *Principal { return p.directOnly() }

// HoldsDirectSuperAdmin says whether the principal has a direct Super admin binding with scope all.
func (p *Principal) HoldsDirectSuperAdmin() bool { return p.holdsDirectSuperAdmin() }

// MayGrant is the grant ceiling for a role over a scope.
func (s *Service) MayGrant(actor *Principal, r Role, sc Scope) bool { return s.mayGrant(actor, r, sc) }

// HoldsEverywhere says whether the actor holds the permission on every server.
func (s *Service) HoldsEverywhere(actor *Principal, perm Perm) bool {
	return s.holdsEverywhere(actor, perm)
}

// ActorKeeps says whether the actor, who holds perm before a change, still holds it after: the config upload must
// not take the uploader's own auth.manage or rbac.manage away (the lockout rule of the UI routes).
func (s *Service) ActorKeeps(actor *Principal, perm Perm, before, after []Binding, rolesBefore, rolesAfter map[string]Role) bool {
	if actor == nil || !s.principalOf(actor, before, rolesBefore).Can(perm, "", nil) {
		return true
	}
	return s.principalOf(actor, after, rolesAfter).Can(perm, "", nil)
}
