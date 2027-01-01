// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package rbac

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
)

// Errors.
var (
	ErrInvalid  = errors.New("rbac: invalid")
	ErrNotFound = errors.New("rbac: not found")
)

// Binding is role + subject + scope.
type Binding struct {
	ID      int64  `json:"id"`
	RoleID  string `json:"roleId"`
	Subject string `json:"subject"`
	Scope   Scope  `json:"scope"`
	// Managed: the binding belongs to the config file.
	Managed bool `json:"-"`
}

// UserSubject is the subject of a user's own bindings.
func UserSubject(userID string) string { return "user:" + userID }

// ServerRef is a server with its current tags.
type ServerRef struct {
	ID   string
	Tags []string
}

// Service keeps roles and bindings and evaluates them against the live
// fleet (tags are read at every check, never cached).
type Service struct {
	db *store.Store
	// Servers lists the fleet with current tags; set by the wiring.
	Servers func() []ServerRef
	// OnChange is called after roles or bindings changed, with the user ids
	// whose access may have changed (their sessions end).
	OnChange func(userIDs []string)
	// OnGrow is called, before OnChange, when the access of these users may
	// have grown (a binding was added, a role they hold gained permissions): a
	// reason to revoke what was prepared under their old access, such as
	// pending invites.
	// An error means the invites could not be revoked: the change is then refused (it runs before the write).
	OnGrow func(userIDs []string) error
	// Active says whether a user may log in (nil: every user counts). The
	// lockout rules count only active Super admins.
	Active func(userID string) bool
	// ActiveErr is Active that can say the database did not answer; it wins when set. A rule that counts Super
	// admins then stops with that error: a count of 0 made of failed lookups would let the last one go.
	ActiveErr func(userID string) (bool, error)
	// TokenOwner returns the owner (user id, "" = none) of an API token by its id; set by the wiring. The error is the
	// database not answering: the change is then refused. A change of the
	// two-factor requirement of a role counts the owners of the tokens bound to it as its holders.
	TokenOwner func(tokenID string) (string, error)
	// OnDeadTokenBindings is called when DeleteRole removed the bindings of tokens that no longer live (subject
	// "token:<id>" and scope kind of each), for the audit log.
	OnDeadTokenBindings func(role Role, removed []Binding)
	// Groups returns the group subjects (group:<provider>:<group>,
	// discord:<guild>:<role>) a user holds right now, from its linked
	// identity; nil = none. Bindings of those subjects apply to the user.
	Groups func(userID string) []string
	// Holders returns the users that hold a group subject right now.
	Holders func(subject string) []string

	// wmu serialises the checked changes (roles.go): a check and its write
	// are one step, so two admins cannot each pass a "last Super admin" check.
	wmu sync.Mutex

	mu       sync.RWMutex
	roles    map[string]Role
	bindings []Binding

	// stale: a write whose outcome is unknown (the connection broke before the answer) or a re-read that failed left
	// the snapshot possibly different from the database. Writes that could grant access are refused while it is
	// true; what is allowed already keeps working (moderation must survive an outage), and a background loop
	// re-reads until it succeeds (staleLoop). A removal whose outcome is unknown is treated as removed: the binding
	// or role leaves the snapshot at once (cutToCommitted) and comes back only if the re-read finds it.
	smu      sync.Mutex
	stale    bool
	staleGen int
	looping  bool
	staleSub map[string]bool
}

// ErrStale is what a write that could grant access gets while the snapshot may differ from the database.
var ErrStale = fmt.Errorf("%w: the roles and bindings in memory may differ from the database after a write whose outcome is unknown, they are read again as soon as the database answers", store.ErrUnavailable)

// Stale reports whether the snapshot may differ from the database (see Service.stale).
func (s *Service) Stale() bool {
	s.smu.Lock()
	defer s.smu.Unlock()
	return s.stale
}

// staleErr is ErrStale while the snapshot is stale: granting writes are refused then.
func (s *Service) staleErr() error {
	if s.Stale() {
		return ErrStale
	}
	return nil
}

// MarkStale says that a write (made by the caller) has an unknown outcome: the snapshot is read again until that
// works. subjects are the users whose access may have changed; their sessions end when it has.
func (s *Service) MarkStale(subjects ...string) {
	s.smu.Lock()
	s.stale = true
	s.staleGen++
	if s.staleSub == nil {
		s.staleSub = map[string]bool{}
	}
	for _, sub := range subjects {
		s.staleSub[sub] = true
	}
	start := !s.looping
	s.looping = true
	s.smu.Unlock()
	if start {
		go s.staleLoop()
	}
}

// unknownOutcome handles the error of a write: when the database did not answer, the write may or may not have
// happened. A removal is treated as done (the ids leave the snapshot now), and the snapshot is marked stale.
func (s *Service) unknownOutcome(err error, removedBindings []int64, deletedRoles []string, subjects ...string) error {
	if err != nil && store.Unavailable(err) {
		if len(removedBindings) > 0 || len(deletedRoles) > 0 {
			s.cutToCommitted(removedBindings, deletedRoles, nil)
		}
		s.MarkStale(subjects...)
	}
	return err
}

// staleFirstWait is the wait before the first re-read of a stale snapshot, doubled up to 10 s after each failed one.
var staleFirstWait = 300 * time.Millisecond

// staleLoop reads the roles and bindings again until it works, then ends the sessions of the users concerned.
func (s *Service) staleLoop() {
	wait := staleFirstWait
	for {
		time.Sleep(wait) // not at once: the database that just failed is given a moment
		if wait < 10*time.Second {
			wait *= 2
		}
		s.smu.Lock()
		gen := s.staleGen
		s.smu.Unlock()
		// under wmu: a checked change (and its own re-read) is not interleaved with this read, so an older answer cannot
		// replace the snapshot a change made meanwhile. s.changed below runs after it is released.
		s.wmu.Lock()
		err := s.load()
		s.wmu.Unlock()
		if err != nil && strings.Contains(err.Error(), "database is closed") {
			s.smu.Lock()
			s.looping = false
			s.smu.Unlock()
			return
		}
		if err == nil {
			s.smu.Lock()
			if s.staleGen == gen {
				subs := make([]string, 0, len(s.staleSub))
				for sub := range s.staleSub {
					subs = append(subs, sub)
				}
				s.stale, s.looping, s.staleSub = false, false, nil
				s.smu.Unlock()
				if len(subs) > 0 {
					s.changed(subs)
				}
				return
			}
			s.smu.Unlock()
		}
	}
}

// New loads custom roles and all bindings.
func New(db *store.Store) (*Service, error) {
	s := &Service{db: db}
	return s, s.load()
}

func (s *Service) load() error {
	roles := map[string]Role{}
	for _, r := range Templates() {
		roles[r.ID] = r
	}
	// a setting that cannot be read is not "no built-in role requires two factors": the snapshot would drop the
	// requirement. The old snapshot stays instead.
	req2fa, broken, err := s.builtin2FA()
	if err != nil {
		return err
	}
	if broken != nil {
		log.Printf("rbac: every built-in role requires two factors, because the setting %s cannot be read: %v. Switch the requirement of one built-in role in the UI (Roles) to write it anew, then set the others", keyBuiltin2FA, broken)
	}
	for id, r := range roles {
		for _, b := range req2fa {
			if b == id {
				r.RequireTwoFactor = true
			}
		}
		roles[id] = r
	}
	rows, err := s.db.DB.Query(`SELECT id,name,permissions,require_two_factor,managed_by FROM roles`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var r Role
		var raw string
		var req int
		var owner string
		if err := rows.Scan(&r.ID, &r.Name, &raw, &req, &owner); err != nil {
			rows.Close()
			return err
		}
		var ps []Perm
		if err := store.ReadJSON(raw, &ps); err != nil {
			log.Printf("rbac: role %s grants nothing: its permissions (roles.permissions): %v. Save its permissions again in the UI, or in the configuration file that owns it", r.ID, err)
			ps = nil
		}
		r.Perms = ps
		r.RequireTwoFactor = req == 1
		r.Managed = owner == ManagedConfig
		if _, builtin := roles[r.ID]; !builtin {
			roles[r.ID] = r
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil { // a cut-short list must not replace the snapshot
		return err
	}
	brows, err := s.db.DB.Query(`SELECT id,role_id,subject,scope_kind,scope_values,managed_by FROM bindings ORDER BY id`)
	if err != nil {
		return err
	}
	defer brows.Close()
	var bs []Binding
	for brows.Next() {
		var b Binding
		var kind, raw, owner string
		if err := brows.Scan(&b.ID, &b.RoleID, &b.Subject, &kind, &raw, &owner); err != nil {
			return err
		}
		b.Managed = owner == ManagedConfig
		b.Scope.Kind = kind
		var err error // of this row alone
		switch kind {
		case ScopeServers:
			err = store.ReadJSON(raw, &b.Scope.Servers)
		case ScopeTags:
			err = store.ReadJSON(raw, &b.Scope.Tags)
		}
		if err != nil {
			log.Printf("rbac: binding %d applies nowhere: its scope (bindings.scope_values): %v. Remove it and add it again", b.ID, err)
			b.Scope.Servers, b.Scope.Tags = nil, nil
		}
		bs = append(bs, b)
	}
	if err := brows.Err(); err != nil { // the snapshot is replaced only by a complete read
		return err
	}
	s.mu.Lock()
	s.roles, s.bindings = roles, bs
	s.mu.Unlock()
	return nil
}

// reloadAfterWrite re-reads roles and bindings after a write that is committed. If the read fails, the old
// snapshot would still hold what the write removed or narrowed: memory is cut back to what was committed (it never
// adds a binding or a role), and the error is returned.
func (s *Service) reloadAfterWrite(removedBindings []int64, deletedRoles []string, updated map[string]Role) error {
	err := s.load()
	if err != nil {
		s.cutToCommitted(removedBindings, deletedRoles, updated)
		s.MarkStale() // read again until it works
	}
	return err
}

// Role returns a role (built-in or custom).
func (s *Service) Role(id string) (Role, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	r, ok := s.roles[id]
	return r, ok
}

// Roles lists all roles, built-ins first.
func (s *Service) Roles() []Role {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Role, 0, len(s.roles))
	for _, r := range s.roles {
		out = append(out, r)
	}
	sort.Slice(out, func(a, b int) bool {
		if out[a].Builtin != out[b].Builtin {
			return out[a].Builtin
		}
		return out[a].Name < out[b].Name
	})
	return out
}

func validScope(sc Scope) bool {
	switch sc.Kind {
	case ScopeAll:
		return true
	case ScopeServers:
		return len(sc.Servers) > 0
	case ScopeTags:
		return len(sc.Tags) > 0
	}
	return false
}

// AddBinding stores a binding. Super admin can only be bound with scope all.
func (s *Service) AddBinding(roleID, subject string, sc Scope) (Binding, error) {
	if err := s.staleErr(); err != nil {
		return Binding{}, err
	}
	role, ok := s.Role(roleID)
	if !ok || strings.TrimSpace(subject) == "" || !validScope(sc) {
		return Binding{}, ErrInvalid
	}
	if roleID == RoleSuperAdmin && sc.Kind != ScopeAll {
		return Binding{}, ErrInvalid
	}
	// Super admin never goes to a group: the lockout rule must not depend on
	// a system outside the commander (an outage or a role removed there)
	if IsGroupSubject(subject) && (!ValidGroupSubject(subject) || roleID == RoleSuperAdmin) {
		return Binding{}, ErrInvalid
	}
	// nor does a role with every permission of Super admin: it would be the same
	if IsGroupSubject(subject) && s.holdsAllSuperAdmin(role.Perms) {
		return Binding{}, ErrGroupSuperAdmin
	}
	vals := []string{}
	if sc.Kind == ScopeServers {
		vals = sc.Servers
	} else if sc.Kind == ScopeTags {
		vals = sc.Tags
	}
	raw, _ := json.Marshal(vals)
	// what was prepared under the old access (invite links) is revoked before the new access exists: a link made for
	// less must never open more, and when the revoking fails the binding is not added
	if err := s.grew([]string{subject}); err != nil {
		return Binding{}, err
	}
	id, err := store.InsertID(s.db.DB, `INSERT INTO bindings(role_id,subject,scope_kind,scope_values,created_at) VALUES(?,?,?,?,?)`,
		roleID, subject, sc.Kind, string(raw), store.Time(time.Now()))
	if err != nil {
		// the row may be there although the answer was lost: the snapshot is read again until it is known
		return Binding{}, s.unknownOutcome(err, nil, nil, subject)
	}
	if err := s.load(); err != nil {
		s.MarkStale(subject) // the grant is in the database: it reaches memory with the next successful read
		return Binding{}, err
	}
	s.changed([]string{subject})
	return Binding{ID: id, RoleID: roleID, Subject: subject, Scope: sc}, nil
}

// RemoveBinding deletes a binding.
func (s *Service) RemoveBinding(id int64) error {
	var subject string
	if err := s.db.DB.QueryRow(`SELECT subject FROM bindings WHERE id=?`, id).Scan(&subject); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			// gone from the database: an earlier call whose answer was lost may have deleted it, and memory may
			// still hold it. Read again now (or, when that fails, cut it and read until it works).
			if lerr := s.reloadAfterWrite([]int64{id}, nil, nil); lerr != nil {
				return lerr
			}
			return ErrNotFound
		}
		return err
	}
	if _, err := s.db.DB.Exec(`DELETE FROM bindings WHERE id=?`, id); err != nil {
		return s.unknownOutcome(err, []int64{id}, nil, subject)
	}
	if err := s.reloadAfterWrite([]int64{id}, nil, nil); err != nil {
		s.changed([]string{subject}) // the binding is gone from memory: end what ran under it
		return err
	}
	s.changed([]string{subject})
	return nil
}

// PutRole creates or replaces a custom role. Built-in ids are reserved.
func (s *Service) PutRole(r Role) error {
	if err := s.staleErr(); err != nil {
		return err
	}
	if _, builtin := map[string]bool{RoleViewer: true, RoleModerator: true, RoleAdmin: true, RoleSuperAdmin: true}[r.ID]; builtin ||
		strings.TrimSpace(r.ID) == "" || strings.TrimSpace(r.Name) == "" {
		return ErrInvalid
	}
	for _, p := range r.Perms {
		if !Known(p) {
			return fmt.Errorf("%w: permission %s", ErrInvalid, p)
		}
	}
	raw, _ := json.Marshal(r.Perms)
	s.mu.RLock()
	var subjects []string
	for _, b := range s.bindings {
		if b.RoleID == r.ID {
			subjects = append(subjects, b.Subject)
		}
	}
	s.mu.RUnlock()
	if err := s.grew(subjects); err != nil { // before the write, see AddBinding
		return err
	}
	if _, err := s.db.DB.Exec(`INSERT INTO roles(id,name,permissions,created_at) VALUES(?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET name=excluded.name, permissions=excluded.permissions`, r.ID, r.Name, string(raw), store.Time(time.Now())); err != nil {
		return s.unknownOutcome(err, nil, nil, subjects...)
	}
	if err := s.reloadAfterWrite(nil, nil, map[string]Role{r.ID: r}); err != nil {
		return err
	}
	s.changed(subjects)
	return nil
}

// usersOf maps subjects to the users they affect: a user subject is that
// user, a group subject is every user that holds it now.
func (s *Service) usersOf(subjects []string) []string {
	seen := map[string]bool{}
	var users []string
	add := func(id string) {
		if !seen[id] {
			seen[id] = true
			users = append(users, id)
		}
	}
	for _, sub := range subjects {
		if id, ok := strings.CutPrefix(sub, "user:"); ok {
			add(id)
		} else if strings.HasPrefix(sub, TokenPrefix) {
			add(sub) // the token's own streams end (they are registered under this id; the owner's sessions stay)
		} else if IsGroupSubject(sub) && s.Holders != nil {
			for _, id := range s.Holders(sub) {
				add(id)
			}
		}
	}
	return users
}

func (s *Service) changed(subjects []string) {
	if users := s.usersOf(subjects); s.OnChange != nil && len(users) > 0 {
		s.OnChange(users)
	}
}

func (s *Service) grew(subjects []string) error {
	if users := s.usersOf(subjects); s.OnGrow != nil && len(users) > 0 {
		return s.OnGrow(users)
	}
	return nil
}

// BindingsOf lists the bindings of one subject.
func (s *Service) BindingsOf(subject string) []Binding {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []Binding
	for _, b := range s.bindings {
		if b.Subject == subject {
			out = append(out, b)
		}
	}
	return out
}

// EffectiveBindings are the bindings that apply to a user: its own and those
// of the groups it holds now.
func (s *Service) EffectiveBindings(userID string) []Binding {
	out := s.BindingsOf(UserSubject(userID))
	if s.Groups != nil {
		for _, g := range s.Groups(userID) {
			out = append(out, s.BindingsOf(g)...)
		}
	}
	return out
}

// Principal resolves the grants of a user (its own bindings and its groups').
func (s *Service) Principal(userID, username string) *Principal {
	return NewPrincipal(userID, username, s.EffectiveBindings(userID), s.Role)
}

// TagScopedUsers returns the ids of users with a tag-scoped binding, direct
// or through a group they hold: their access changes when a server's tags
// change.
func (s *Service) TagScopedUsers() []string {
	s.mu.RLock()
	var subjects []string
	for _, b := range s.bindings {
		if b.Scope.Kind == ScopeTags {
			subjects = append(subjects, b.Subject)
		}
	}
	s.mu.RUnlock()
	return s.usersOf(subjects)
}

func (s *Service) servers() []ServerRef {
	if s.Servers == nil {
		return nil
	}
	return s.Servers()
}

// Tags returns the current tags of a server.
func (s *Service) Tags(serverID string) ([]string, bool) {
	for _, r := range s.servers() {
		if r.ID == serverID {
			return r.Tags, true
		}
	}
	return nil, false
}

// Can evaluates perm for p on a server using its live tags. An unknown
// server is denied (except for global-only permissions).
func (s *Service) Can(p *Principal, perm Perm, serverID string) bool {
	if IsGlobal(perm) {
		return p.Can(perm, "", nil)
	}
	tags, ok := s.Tags(serverID)
	return ok && p.Can(perm, serverID, tags)
}

// Servers returns the ids of servers where p has perm, in fleet order.
func (s *Service) ServersWith(p *Principal, perm Perm) []string {
	out := []string{}
	for _, r := range s.servers() {
		if p.Can(perm, r.ID, r.Tags) {
			out = append(out, r.ID)
		}
	}
	return out
}

// Any reports whether p has perm on at least one server (global-only: globally).
func (s *Service) Any(p *Principal, perm Perm) bool {
	if IsGlobal(perm) {
		return p.Can(perm, "", nil)
	}
	return s.All(p, perm) || len(s.ServersWith(p, perm)) > 0
}

// All reports whether p has perm on every server (and at least by a scope-all
// binding, so servers added later are covered too).
func (s *Service) All(p *Principal, perm Perm) bool {
	if IsGlobal(perm) {
		return p.Can(perm, "", nil)
	}
	for _, g := range p.grants {
		if g.Perms[perm] && g.Scope.Kind == ScopeAll && p.Can(perm, "", nil) {
			return true
		}
	}
	return false
}
