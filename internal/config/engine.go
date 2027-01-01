// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package config

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/audit"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/auth"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/fleet"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/history"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/idp"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
)

// Owner is what the objects of the file carry in managed_by.
const Owner = rbac.ManagedConfig

// SettingOwners is the settings key that lists the settings the file owns (a JSON list of their file names).
const SettingOwners = "config_owned_settings"

// SettingServerPins is the settings key of the server ids the file's entries resolved to (a JSON map from the
// lower-case server name in the file to the id): a rename never moves an entry to another server.
const SettingServerPins = "config_server_pins"

// SettingRolePins is the same for roles made in the UI: the id a role name of the file's bindings first resolved
// to. A rename never moves a binding of the file to another role.
const SettingRolePins = "config_role_pins"

// SettingUploader is the settings key of the account that uploaded the stored file: every later apply of the
// file runs with that account's current grants.
const SettingUploader = "config_uploader"

// The settings the file can own.
const (
	SettingLocalLogin = "localLogin"
	SettingRetention  = "identifierRetentionDays"
)

// Engine plans a file against the live state and applies it.
type Engine struct {
	DB    *store.Store
	RBAC  *rbac.Service
	IDP   *idp.Service
	Auth  *auth.Service
	Fleet *fleet.Fleet
	Audit *audit.Log
	// PublicURLFlag is -public-url ("" = not given): the file's publicUrl may not contradict it.
	PublicURLFlag string
	// Getenv resolves ${ENV} secret references (nil: os.Getenv).
	Getenv func(string) string
	// ReloadServices makes the services re-read their state after a commit (nil: RBAC and IDP reload). It runs under
	// RBAC.WithLock: it must call RBAC.ReloadHeld, not Reload.
	ReloadServices func() error
	// RetryDelays are the waits between the tries to re-read the services after a commit (nil: 25 ms, 100 ms, 400 ms).
	RetryDelays []time.Duration
}

// msgFileChanged is the answer when what was read ahead no longer fits the file: nothing is read under the locks.
const msgFileChanged = "the file changed while it was read, try again"

func fileChangedProblem() Problem {
	return Problem{Line: 1, Column: 1, Code: "file_changed", Message: msgFileChanged}
}

// defaultRetryDelays bound the tries to re-read the services after a commit.
var defaultRetryDelays = []time.Duration{25 * time.Millisecond, 100 * time.Millisecond, 400 * time.Millisecond}

// reloadOnce makes the services re-read their state once (ReloadServices, or RBAC and IDP). The caller holds the
// lock of the checked RBAC changes (RBAC.WithLock): a read of the roles and bindings must not interleave with a change.
func (e *Engine) reloadOnce() error {
	if e.ReloadServices != nil {
		return e.ReloadServices()
	}
	if err := e.RBAC.ReloadHeld(); err != nil {
		return err
	}
	return e.IDP.Reload()
}

// rebuildServices re-reads the services from the database, with a bounded number of retries. It runs inside the
// apply, under RBAC.WithLock.
func (e *Engine) rebuildServices() error {
	delays := e.RetryDelays
	if delays == nil {
		delays = defaultRetryDelays
	}
	err := e.reloadOnce()
	for _, d := range delays {
		if err == nil {
			break
		}
		time.Sleep(d)
		err = e.reloadOnce()
	}
	return err
}

// Change is one applied (or, in a dry run, planned) change.
type Change struct {
	Kind   string `json:"kind"`   // role, binding, provider, tags, setting
	Action string `json:"action"` // create, update, adopt, delete, release
	Name   string `json:"name"`
}

// Pending is something the file names that does not exist yet: it waits and is reported.
type Pending struct {
	Kind   string `json:"kind"` // user, server
	Name   string `json:"name"`
	Line   int    `json:"line"`
	Column int    `json:"column"`
}

// Result is what a run did or would do.
type Result struct {
	Changes  []Change  `json:"changes"`
	Pending  []Pending `json:"pending"`
	Warnings []Problem `json:"warnings"`
	// Stale: the change is committed but the services could not re-read it (the Manager keeps retrying).
	Stale bool `json:"-"`
}

// OwnedSettings returns the settings the file owns now. An error is the database not answering, or a broken value
// (BrokenStateError): the settings are then not known to be free (the UI must refuse to change them).
func OwnedSettings(db *store.Store) (map[string]bool, error) {
	var l []string
	if err := readState(db, SettingOwners, &l); err != nil {
		return nil, err
	}
	m := map[string]bool{}
	for _, k := range l {
		m[k] = true
	}
	return m, nil
}

// ---- the plan ----

type roleOp struct {
	action string // create, update, adopt, delete
	role   rbac.Role
	old    rbac.Role
	idx    int
}

type bindOp struct {
	add     bool // false: delete
	adopt   bool
	id      int64 // existing binding (delete, adopt)
	role    rbac.Role
	subject string
	scope   rbac.Scope
	// token: the binding of an API token to a role that leaves the file (goes with the role, not checked as a grant)
	token bool
}

type provOp struct {
	action string // create, update, adopt, delete
	id     string
	in     idp.Input
	// enabled is the desired state; identity: the change touches what decides who a person is
	enabled  bool
	identity bool
	idx      int
}

type tagOp struct {
	action string // update, adopt, claim, release
	id     string
	name   string
	tags   []string
}

type plan struct {
	e     *Engine
	f     *File
	base  string
	actor *rbac.Principal
	probs []Problem
	res   Result

	bsBefore    []rbac.Binding
	rolesBefore map[string]rbac.Role
	roleOps     []roleOp
	postRoles   map[string]rbac.Role // id -> role after
	bindOps     []bindOp
	provOps     []provOp
	postProv    map[string]provState
	tagOps      []tagOp
	postTags    map[string][]string // server id -> tags after
	serverIDs   map[string]string   // lower-case name -> id
	localOff    *bool
	retention   *int
	owners      []string
	prevOwned   map[string]bool // the settings the file owned before this run
	lost        lostPins

	pre         *Prefetched
	pins        map[string]string // lower-case server name in the file -> server id, as stored
	newPins     map[string]string // the same after this run
	rolePins    map[string]string // lower-case name of a UI role in the file's bindings -> role id, as stored
	newRolePins map[string]string // the same after this run
	serverNames map[string]string // server id -> current name
	renamed     map[string]bool
	// roleRenamed: the role names that were reported as renamed already (once per name and apply)
	roleRenamed map[string]bool
	deleted     map[string]bool // lower-case names reported as server_deleted
	tokenRevoke []tokenRef
	tokenHit    []tokenRef
	missed      bool // a secret file was not in the prefetch
}

// tokenRef is an API token whose binding to a role that leaves the file goes.
type tokenRef struct{ id, name, owner string }

type provState struct {
	kind     string
	enabled  bool
	guild    string
	identity bool // a change that makes the provider's accounts unusable until it is proven right
}

// actorID is the account an upload's changes are written for ("" for a file on disk).
func (p *plan) actorID() string {
	if p.actor == nil {
		return ""
	}
	return p.actor.UserID
}

// dbFail records that the state could not be read while the file was planned (the database did not answer, or a stored
// value is broken): the file is refused and nothing is applied (what could not be read is never taken for "nothing
// there"). The cause goes to the program log only.
func (p *plan) dbFail(err error) {
	if err == nil {
		return
	}
	var broken *BrokenStateError
	if errors.As(err, &broken) {
		log.Printf("config: %v", err)
		p.probs = append(p.probs, Problem{Line: 1, Column: 1, Code: "broken_state",
			Message: fmt.Sprintf("the stored setting %s cannot be read, nothing was changed", broken.Key),
			Hint:    RepairHint})
		return
	}
	for _, pr := range p.probs {
		if pr.Code == "database" {
			return
		}
	}
	log.Printf("config: the file was not judged: %v", err)
	p.probs = append(p.probs, Problem{Line: 1, Column: 1, Code: "database",
		Message: "the database did not answer, nothing was changed",
		Hint:    "try again; the file was not judged"})
}

func (p *plan) add(path, code, msg, hint string) {
	pos := p.f.Pos(path)
	p.probs = append(p.probs, Problem{Line: pos.Line, Column: pos.Column, Path: path, Code: code, Message: msg, Hint: hint})
}

func (e *Engine) getenv(k string) string {
	if e.Getenv != nil {
		return e.Getenv(k)
	}
	return os.Getenv(k)
}

// msgSecretOutside is the one answer for every secret file of an upload that may not be used: a path outside the
// secrets directory, a file that is not there, a link that leads out. It does not say which, so the check of a file
// tells nothing about the host's disk.
const msgSecretOutside = "a file set in the UI may only name an existing file in the secrets directory of the data directory" //nolint:gosec // G101: a message

// readSecretFile reads a secret from a regular file, at most MaxSecretLen+1 bytes (so a device or a huge file
// cannot hang or fill the commander). With restrict set, the file must lie inside that directory, judged by its name
// first and again with symlinks resolved: a file set in the UI may only name files the host put there on purpose,
// and no other path is looked at. The file is opened without blocking (a FIFO would otherwise hang the open) and
// checked as a regular file on the open descriptor.
func readSecretFile(file, restrict string) ([]byte, string) {
	inside := func(root, p string) bool {
		rel, err := filepath.Rel(root, p)
		return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
	}
	fail := "cannot read the secret file"
	if restrict != "" {
		fail = msgSecretOutside
		if !inside(filepath.Clean(restrict), filepath.Clean(file)) {
			return nil, fail
		}
	}
	resolved, err := filepath.EvalSymlinks(file)
	if err != nil {
		return nil, fail
	}
	if restrict != "" {
		root, err := filepath.EvalSymlinks(restrict)
		if err != nil || !inside(root, resolved) {
			return nil, fail
		}
	}
	f, err := os.OpenFile(resolved, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, fail
	}
	defer func() { _ = f.Close() }()
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		return nil, "the secret file is not a regular file"
	}
	b, err := io.ReadAll(io.LimitReader(f, int64(idp.MaxSecretLen)+1))
	if err != nil {
		return nil, "cannot read the secret file"
	}
	return b, ""
}

// secretRead is what reading one secret file gave.
type secretRead struct {
	b   []byte
	why string
	// sig is the modification time and size taken before the read: a later change of the file shows against it
	sig string
}

// Prefetched is a file's secret files read ahead of the locks: the read of a file on disk never happens while the
// admin lock, the reload lock or the RBAC lock is held.
type Prefetched struct {
	restricted bool
	base       string
	files      map[string]secretRead
}

// secretLocation is the path a provider's secret file is read from, and the directory it must lie in (uploads).
func secretLocation(base, file string, restricted bool) (path, restrict string) {
	path = file
	if !filepath.IsAbs(file) && base != "" {
		path = filepath.Join(base, file)
	}
	if restricted {
		restrict = filepath.Join(base, "secrets")
	}
	return path, restrict
}

// Prefetch reads the secret files of the providers of a parsed file. restricted is true for a file set in the UI.
func (e *Engine) Prefetch(f *File, base string, restricted bool) *Prefetched {
	pre := &Prefetched{restricted: restricted, base: base, files: map[string]secretRead{}}
	if f == nil {
		return pre
	}
	for _, fp := range f.Providers {
		if fp.ClientSecretFile == "" || fp.ClientSecret != "" {
			continue
		}
		path, restrict := secretLocation(base, fp.ClientSecretFile, restricted)
		if _, done := pre.files[path]; done {
			continue
		}
		sig := fileSig(path)
		b, why := readSecretFile(path, restrict)
		pre.files[path] = secretRead{b, why, sig}
	}
	return pre
}

// readSecret answers from what was read ahead. It never reads a file when a prefetch exists: that would happen under
// the locks. A file the prefetch lacks (the config file changed meanwhile) is a miss. Without a prefetch (-check-config
// holds no lock) the file is read here.
func (p *plan) readSecret(path, restrict string) ([]byte, string) {
	if p.pre == nil {
		return readSecretFile(path, restrict)
	}
	if r, ok := p.pre.files[path]; ok {
		return r.b, r.why
	}
	p.missed = true
	return nil, msgFileChanged
}

// Run checks the file against the live state and, with apply set, writes it as one transaction. A file with any
// problem writes nothing. actor is the account that uploaded the file (its grants bound what the file may grant);
// nil is the host, whose disk file may grant anything the rules allow. baseDir resolves relative secret files.
func (e *Engine) Run(f *File, baseDir string, actor *rbac.Principal, apply bool) (*Result, []Problem) {
	return e.RunWith(f, baseDir, actor, apply, nil)
}

// RunWith is Run with the secret files read ahead (nil: read them now, before the RBAC lock is taken).
func (e *Engine) RunWith(f *File, baseDir string, actor *rbac.Principal, apply bool, pre *Prefetched) (*Result, []Problem) {
	if pre == nil {
		pre = e.Prefetch(f, baseDir, actor != nil)
	} else if pre.restricted != (actor != nil) || pre.base != baseDir {
		// read ahead for another kind of file or another place: it is never read again here, under the caller's locks
		return &Result{Changes: []Change{}, Pending: []Pending{}, Warnings: []Problem{}}, []Problem{fileChangedProblem()}
	}
	p := &plan{e: e, f: f, base: baseDir, actor: actor, pre: pre, res: Result{Changes: []Change{}, Pending: []Pending{}, Warnings: []Problem{}}}
	var execErr error
	var post func()
	_ = e.RBAC.WithLock(func() error { // the error is execErr
		p.collect()
		if len(p.probs) == 0 {
			post, execErr = p.execute(apply)
		}
		return nil
	})
	// what ends sessions, disables accounts and revokes tokens runs after the lock: some of it takes it again
	if post != nil && execErr == nil {
		post()
	}
	if execErr != nil {
		// the reason goes to the program log only: a connect error names the database host, port, name and user, and
		// this text is in the API answer
		log.Printf("config: the change could not be written: %v", execErr)
		msg := "the change could not be written, nothing was changed"
		if store.Unavailable(execErr) {
			msg += ": the database did not answer"
		}
		p.probs = append(p.probs, Problem{Line: 1, Column: 1, Code: "apply", Message: msg})
	}
	sort.SliceStable(p.probs, func(i, j int) bool {
		if p.probs[i].Line != p.probs[j].Line {
			return p.probs[i].Line < p.probs[j].Line
		}
		return p.probs[i].Column < p.probs[j].Column
	})
	if len(p.probs) > 0 {
		return &p.res, p.probs
	}
	return &p.res, nil
}

func (p *plan) collect() {
	if p.e.RBAC.Stale() { // the snapshot may differ from the database: a plan made on it could grant what is not there
		p.dbFail(rbac.ErrStale)
	}
	p.readState()
	if len(p.probs) > 0 { // judged without this, the file would show mistakes it does not have
		return
	}
	p.bsBefore, p.rolesBefore = p.e.RBAC.Snapshot()
	p.postRoles = map[string]rbac.Role{}
	for k, v := range p.rolesBefore {
		p.postRoles[k] = v
	}
	p.planServers()
	p.planRoles()
	p.planProviders()
	p.planBindings()
	p.planTokenBindings()
	p.planSettings()
	p.checkRoleUse()
	p.checkLockout()
	p.checkGroupSuperAdmin()
	p.checkActor()
}

// readState reads what the commander remembers of earlier runs.
func (p *plan) readState() {
	var errs [4]error
	p.prevOwned, errs[0] = OwnedSettings(p.e.DB)
	p.pins, errs[1] = loadPins(p.e.DB)
	p.rolePins, errs[2] = loadPinsOf(p.e.DB, SettingRolePins)
	errs[3] = readState(p.e.DB, SettingLostPins, &p.lost)
	for _, err := range errs {
		p.dbFail(err)
	}
	if len(p.probs) == 0 {
		p.checkLostPins()
	}
}

// ---- servers and tags ----

func (p *plan) planServers() {
	p.serverIDs = map[string]string{}
	p.serverNames = map[string]string{}
	p.postTags = map[string][]string{}
	p.newPins = map[string]string{}
	p.renamed = map[string]bool{}
	p.deleted = map[string]bool{}
	managed := map[string]bool{}
	names := map[string]string{}
	for _, s := range p.e.Fleet.List() {
		p.serverIDs[strings.ToLower(s.Name)] = s.ID
		p.serverNames[s.ID] = s.Name
		p.postTags[s.ID] = fleet.NormTags(s.Tags)
		names[s.ID] = s.Name
		m, merr := p.e.Fleet.TagsManagedErr(s.ID)
		if errors.Is(merr, sql.ErrNoRows) { // deleted since the list was made: nothing to plan for it
			continue
		}
		p.dbFail(merr)
		managed[s.ID] = m
	}
	listed := map[string]bool{}
	entryOf := map[string]int{}
	for i, st := range p.f.ServerTags {
		path := fmt.Sprintf("serverTags[%d]", i)
		id, state := p.resolveServer(st.Server, path+".server")
		if state == serverDeleted {
			// a tombstone: the entry applies to no server; its tags still count as known tags
			p.postTags[pendingTagKey] = append(p.postTags[pendingTagKey], st.Tags...)
			continue
		}
		if state == serverAbsent {
			if p.actor != nil {
				p.add(path+".server", "unknown_server", fmt.Sprintf("no server is named %q: create the server first", st.Server),
					"a file set in the UI names only servers that exist; a file on disk may wait for a server")
				continue
			}
			pos := p.f.Pos(path + ".server")
			p.res.Pending = append(p.res.Pending, Pending{Kind: "server", Name: st.Server, Line: pos.Line, Column: pos.Column})
			// tags of entries for servers that are not there yet still count as known tags
			p.postTags[pendingTagKey] = append(p.postTags[pendingTagKey], st.Tags...)
			continue
		}
		if first, dup := entryOf[id]; dup {
			p.add(path+".server", "server_twice", fmt.Sprintf("serverTags[%d] already names this server (%q)", first, names[id]),
				"two names of one server would overwrite each other's tags: keep one entry, with the server's current name")
			continue
		}
		entryOf[id] = i
		listed[id] = true
		want := fleet.NormTags(st.Tags)
		cur := p.postTags[id]
		same := strings.Join(want, "\x00") == strings.Join(cur, "\x00")
		switch {
		case managed[id] && same:
		case managed[id]:
			p.tagOps = append(p.tagOps, tagOp{"update", id, names[id], want})
		case len(cur) == 0 || same:
			p.tagOps = append(p.tagOps, tagOp{"claim", id, names[id], want})
		case st.Adopt:
			p.tagOps = append(p.tagOps, tagOp{"adopt", id, names[id], want})
		default:
			p.add(path+".server", "tags_conflict", fmt.Sprintf("the tags of the server %q were set in the UI", names[id]),
				"clear them in the UI, or add adopt: true to this entry to hand them to the file")
			continue
		}
		p.postTags[id] = want
	}
	for id, m := range managed {
		if m && !listed[id] {
			p.tagOps = append(p.tagOps, tagOp{"release", id, names[id], []string{}})
			p.postTags[id] = []string{}
		}
	}
}

// pendingTagKey collects the tags of entries for servers that are not there yet: valid targets of a binding's scope.
var pendingTagKey = "\x00pending"

// loadPins reads the stored name -> server id pins.
func loadPins(db *store.Store) (map[string]string, error) { return loadPinsOf(db, SettingServerPins) }

// loadPinsOf reads one of the stored name -> id pin maps (servers, roles).
func loadPinsOf(db *store.Store, key string) (map[string]string, error) {
	m := map[string]string{}
	return m, readState(db, key, &m)
}

// resolveServer finds the server a name in the file stands for. The first time a name resolves, the server id is
// pinned; from then on the entry follows that id, whatever the server is called now. A server renamed away from its
// name is reported (the file should follow), and another server that takes the old name is never matched. A pin whose
// server was deleted stays as a tombstone: the entry applies to no server (server_deleted, the file should be
// updated), and the name is never looked up again for it.
func (p *plan) resolveServer(name, path string) (string, serverState) {
	key := strings.ToLower(strings.TrimSpace(name))
	id, state := pickServer(key, p.pins, p.serverIDs, p.serverNames)
	switch state {
	case serverAbsent:
		return "", serverAbsent
	case serverDeleted:
		p.newPins[key] = id
		if !p.deleted[key] {
			p.deleted[key] = true
			pos := p.f.Pos(path)
			p.res.Warnings = append(p.res.Warnings, Problem{Line: pos.Line, Column: pos.Column, Path: path, Code: "server_deleted",
				Message: fmt.Sprintf("the server %q was deleted: the entry applies to no server, and a server that takes the name does not inherit it", strings.TrimSpace(name)),
				Hint:    "remove the entry from the file, or name the server it is meant for"})
		}
		return id, serverDeleted
	}
	p.newPins[key] = id
	if cur := p.serverNames[id]; strings.ToLower(cur) != key && !p.renamed[key] {
		p.renamed[key] = true
		pos := p.f.Pos(path)
		p.res.Warnings = append(p.res.Warnings, Problem{Line: pos.Line, Column: pos.Column, Path: path, Code: "server_renamed",
			Message: fmt.Sprintf("the server %q was renamed to %q: the entry keeps applying to it, update the file", strings.TrimSpace(name), cur),
			Hint:    "change the name in this entry to the server's new name"})
	}
	return id, serverLive
}

func (p *plan) knownTag(tag string) bool {
	for _, tags := range p.postTags {
		for _, t := range tags {
			if t == tag {
				return true
			}
		}
	}
	return false
}

// ---- roles ----

func (p *plan) planRoles() {
	p.newRolePins = map[string]string{}
	p.roleRenamed = map[string]bool{}
	byName := map[string]rbac.Role{}
	for _, r := range p.rolesBefore {
		byName[strings.ToLower(r.Name)] = r
	}
	matched := map[string]bool{}
	for i, fr := range p.f.Roles {
		name := strings.TrimSpace(fr.Name)
		perms := make([]rbac.Perm, 0, len(fr.Permissions))
		for _, s := range fr.Permissions {
			perms = append(perms, rbac.Perm(s))
		}
		norm, err := rbac.NormalizePerms(perms)
		if err != nil {
			continue // reported by the static check
		}
		want := rbac.Role{Name: name, Perms: norm, RequireTwoFactor: fr.RequireTwoFactor, Managed: true}
		old, exists := byName[strings.ToLower(name)]
		switch {
		case !exists:
			want.ID = rbac.ConfigRoleID(name)
			p.roleOps = append(p.roleOps, roleOp{action: "create", role: want, idx: i})
		case old.Builtin:
			continue
		case old.Managed:
			want.ID = old.ID
			matched[old.ID] = true
			if old.Name != want.Name || old.RequireTwoFactor != want.RequireTwoFactor || !samePerms(old.Perms, want.Perms) {
				p.roleOps = append(p.roleOps, roleOp{action: "update", role: want, old: old, idx: i})
			}
		case fr.Adopt:
			want.ID = old.ID
			matched[old.ID] = true
			p.roleOps = append(p.roleOps, roleOp{action: "adopt", role: want, old: old, idx: i})
		default:
			p.add(fmt.Sprintf("roles[%d].name", i), "role_conflict", fmt.Sprintf("the role %q already exists and is owned by the UI", name),
				"delete it in the UI, or add adopt: true to this entry to hand it to the file")
			continue
		}
		p.postRoles[want.ID] = want
	}
	for _, r := range p.rolesBefore {
		if r.Managed && !matched[r.ID] {
			if _, still := p.postRoles[r.ID]; still && p.inFile(r.ID) {
				continue
			}
			p.roleOps = append(p.roleOps, roleOp{action: "delete", role: r, old: r})
			delete(p.postRoles, r.ID)
		}
	}
}

// inFile: a managed role that a role entry of the file still creates or updates under its id.
func (p *plan) inFile(id string) bool {
	for _, op := range p.roleOps {
		if op.action != "delete" && op.role.ID == id {
			return true
		}
	}
	return false
}

func samePerms(a, b []rbac.Perm) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// roleByName finds the role a binding of the file names. A built-in role and a role of the file resolve by name.
// A role made in the UI is pinned the first time its name resolves, and the name keeps resolving to that role,
// whatever it is called now: renaming roles never moves a binding of the file to another role (a pin whose role is
// gone is dropped, and the name is looked up again).
func (p *plan) roleByName(name string) (rbac.Role, bool) {
	key := strings.ToLower(strings.TrimSpace(name))
	var named *rbac.Role
	for _, r := range p.postRoles {
		if strings.EqualFold(r.Name, strings.TrimSpace(name)) {
			r := r
			named = &r
		}
	}
	if named != nil && (named.Builtin || named.Managed) {
		return *named, true
	}
	if r, ok := pinnedRole(p.rolePins, key, p.postRoles); ok {
		p.newRolePins[key] = r.ID
		return r, true
	}
	if named != nil {
		p.newRolePins[key] = named.ID
		return *named, true
	}
	return rbac.Role{}, false
}

// warnRoleRenamed is server_renamed for a role: the name in the file resolves to a role made in the UI by its pin, and
// that role is called something else now. The entry keeps applying to it; the file should follow.
func (p *plan) warnRoleRenamed(name string, r rbac.Role, ok bool, path string) {
	key := strings.ToLower(strings.TrimSpace(name))
	if !ok || r.Builtin || r.Managed || strings.EqualFold(r.Name, strings.TrimSpace(name)) || p.roleRenamed[key] {
		return
	}
	p.roleRenamed[key] = true
	pos := p.f.Pos(path)
	p.res.Warnings = append(p.res.Warnings, Problem{Line: pos.Line, Column: pos.Column, Path: path, Code: "role_renamed",
		Message: fmt.Sprintf("the role %q was renamed to %q: the binding keeps applying to it, update the file", strings.TrimSpace(name), r.Name),
		Hint:    "change the role name in this entry to the role's new name"})
}

// pinnedRole is the role made in the UI that the name is pinned to, if it still exists.
func pinnedRole(pins map[string]string, key string, roles map[string]rbac.Role) (rbac.Role, bool) {
	r, ok := roles[pins[key]]
	return r, ok && !r.Builtin && !r.Managed
}

// ---- providers ----

func (p *plan) planProviders() {
	p.postProv = map[string]provState{}
	for _, pr := range p.e.IDP.List() {
		p.postProv[pr.ID] = provState{kind: pr.Kind, enabled: pr.Enabled, guild: pr.Config.GuildID}
	}
	listed := map[string]bool{}
	for i, fp := range p.f.Providers {
		path := fmt.Sprintf("providers[%d]", i)
		if fp.Kind != idp.KindOIDC && fp.Kind != idp.KindDiscord {
			continue
		}
		listed[fp.ID] = true
		old, exists := p.e.IDP.Get(fp.ID)
		for _, other := range p.e.IDP.List() {
			if other.ID != fp.ID && strings.EqualFold(other.Name, strings.TrimSpace(fp.Name)) {
				p.add(path+".name", "provider_name", fmt.Sprintf("another provider is already named %q", other.Name), "")
			}
		}
		secret, ok := p.secretOf(path, fp)
		if !ok {
			continue
		}
		name := strings.TrimSpace(fp.Name)
		in := idp.Input{ID: fp.ID, Kind: fp.Kind, Name: &name, ClientID: &fp.ClientID, ClientSecret: secret}
		if fp.Kind == idp.KindOIDC {
			in.Issuer = &fp.Issuer
			sc := fp.Scopes
			in.Scopes = &sc
			gc := fp.GroupClaim
			in.GroupClaim = &gc
			ed := fp.AllowedEmailDomains
			in.EmailDomains = &ed
		} else {
			in.GuildID = &fp.GuildID
		}
		if fp.Enabled && p.publicURL() == "" {
			p.add(path+".enabled", "public_url_required", "a provider can only be enabled when the commander has a public URL",
				"set -public-url (PANEL_PUBLIC_URL) or settings.publicUrl in this file")
			continue
		}
		op := provOp{id: fp.ID, in: in, enabled: fp.Enabled, idx: i}
		switch {
		case !exists:
			if p.e.IDP.Retired(fp.ID) {
				p.add(path+".id", "provider_id_retired", fmt.Sprintf("the id %q belonged to a provider that was removed, and ids are never reused", fp.ID), "use another id")
				continue
			}
			if _, err := idp.PrepareConfig(fp.Kind, idp.Config{}, in); err != nil {
				p.add(path, "provider", "the provider settings are incomplete or invalid", "oidc needs issuer and clientId, discord needs guildId and clientId")
				continue
			}
			op.action = "create"
		default:
			if old.Kind != fp.Kind {
				p.add(path+".kind", "provider_kind", fmt.Sprintf("the provider %q is of kind %s and cannot become %s", fp.ID, old.Kind, fp.Kind), "")
				continue
			}
			if !old.Managed && !fp.Adopt {
				p.add(path+".id", "provider_conflict", fmt.Sprintf("the provider %q already exists and is owned by the UI", fp.ID),
					"delete it in the UI, or add adopt: true to this entry to hand it to the file")
				continue
			}
			in.ClientSecret = ""
			if !p.e.IDP.SecretEquals(fp.ID, secret) {
				in.ClientSecret = secret
			}
			identity, err := p.e.IDP.ChangesIdentity(fp.ID, in)
			if err != nil {
				p.add(path, "provider", "the provider settings are invalid", "")
				continue
			}
			if cfg, err := idp.PrepareConfig(fp.Kind, old.Config, in); err == nil && cfg.Issuer != old.Config.Issuer {
				// a file set in the UI that moves the provider but keeps its stored secret would send that secret to the
				// new issuer: it must bring a new one (a file on disk is the host's own decision)
				if p.actor != nil && in.ClientSecret == "" {
					p.add(path+".issuer", "issuer_secret", "a changed issuer needs a new client secret: the stored one belongs to the old issuer",
						"put the new issuer's secret into the secret file")
					continue
				}
				linked, lerr := p.e.IDP.LinkedCount(fp.ID)
				if lerr != nil {
					p.dbFail(lerr)
					continue
				}
				if linked > 0 {
					p.add(path+".issuer", "issuer_locked", "the issuer cannot change while accounts are linked to the provider", "a person at another issuer is another person")
					continue
				}
			}
			op.identity = identity
			changed := identity || old.Name != name || old.Enabled != fp.Enabled || !old.Managed
			if !changed {
				p.postProv[fp.ID] = provState{kind: fp.Kind, enabled: fp.Enabled, guild: old.Config.GuildID}
				continue
			}
			op.action = "update"
			if !old.Managed {
				op.action = "adopt"
			}
		}
		guild := fp.GuildID
		p.postProv[fp.ID] = provState{kind: fp.Kind, enabled: fp.Enabled, guild: guild, identity: op.identity && exists && old.Enabled}
		p.provOps = append(p.provOps, op)
	}
	for _, pr := range p.e.IDP.List() {
		if pr.Managed && !listed[pr.ID] {
			p.provOps = append(p.provOps, provOp{action: "delete", id: pr.ID})
			delete(p.postProv, pr.ID)
		}
	}
}

func (p *plan) publicURL() string {
	if p.f.Settings != nil && p.f.Settings.PublicURL != "" && p.e.IDP.PublicURL == "" {
		u, _ := idp.ParsePublicURL(p.f.Settings.PublicURL)
		return u
	}
	return p.e.IDP.PublicURL
}

// secretOf reads the client secret a provider entry references.
func (p *plan) secretOf(path string, fp Provider) (string, bool) {
	switch {
	case fp.ClientSecret != "":
		m := envRef.FindStringSubmatch(fp.ClientSecret)
		if m == nil {
			return "", false // reported as an inline secret
		}
		if p.actor != nil {
			p.add(path+".clientSecret", "secret_env_upload", "a file set in the UI cannot read the commander's environment",
				"use clientSecretFile: secrets/<name>.secret (a file in the secrets directory of the data directory), or put the file on disk and start with -config")
			return "", false
		}
		v := p.e.getenv(m[1])
		if v == "" {
			p.add(path+".clientSecret", "secret_env", fmt.Sprintf("the environment variable %s is not set or empty", m[1]), "")
			return "", false
		}
		return p.checkSecretLen(path+".clientSecret", v)
	case fp.ClientSecretFile != "":
		file, restrict := secretLocation(p.base, fp.ClientSecretFile, p.actor != nil)
		if p.actor != nil && filepath.Clean(file) != filepath.Join(restrict, fp.ID+".secret") {
			p.add(path+".clientSecretFile", "secret_file_provider", fmt.Sprintf("a file set in the UI may name only secrets/%s.secret for the provider %q", fp.ID, fp.ID),
				"the host puts the secret there; every provider has its own file")
			return "", false
		}
		b, why := p.readSecret(file, restrict)
		if p.missed {
			p.add(path+".clientSecretFile", "file_changed", msgFileChanged, "")
			return "", false
		}
		if why != "" {
			p.add(path+".clientSecretFile", "secret_file", fmt.Sprintf("%s (%s)", why, fp.ClientSecretFile), "check the path and that the commander may read it")
			return "", false
		}
		v := strings.TrimRight(string(b), "\r\n")
		if v == "" {
			p.add(path+".clientSecretFile", "secret_file", fmt.Sprintf("the secret file %s is empty", fp.ClientSecretFile), "")
			return "", false
		}
		if p.actor != nil && p.e.IDP != nil {
			for _, other := range p.e.IDP.List() {
				if other.ID != fp.ID && p.e.IDP.SecretEquals(other.ID, v) {
					p.add(path+".clientSecretFile", "secret_shared", "this secret is already the client secret of another provider", "every provider has its own secret")
					return "", false
				}
			}
		}
		return p.checkSecretLen(path+".clientSecretFile", v)
	}
	return "", false
}

func (p *plan) checkSecretLen(path, v string) (string, bool) {
	if len(v) > idp.MaxSecretLen {
		p.add(path, "secret_length", fmt.Sprintf("the secret is longer than %d bytes", idp.MaxSecretLen), "")
		return "", false
	}
	return v, true
}

// ---- bindings ----

func scopeKey(sc rbac.Scope) string {
	sc = rbac.NormalizeScope(sc)
	vals := append(append([]string{}, sc.Servers...), sc.Tags...)
	sort.Strings(vals)
	return sc.Kind + ":" + strings.Join(vals, ",")
}

func bindingKey(roleID, subject string, sc rbac.Scope) string {
	return roleID + "|" + subject + "|" + scopeKey(sc)
}

func (p *plan) planBindings() {
	existing := map[string]rbac.Binding{}
	for _, b := range p.bsBefore {
		k := bindingKey(b.RoleID, b.Subject, b.Scope)
		if cur, ok := existing[k]; !ok || (!cur.Managed && b.Managed) {
			existing[k] = b
		}
	}
	kept := map[int64]bool{}
	seen := map[string]bool{}
	for i, fb := range p.f.Bindings {
		path := fmt.Sprintf("bindings[%d]", i)
		role, ok := p.roleByName(fb.Role)
		p.warnRoleRenamed(fb.Role, role, ok, path+".role")
		if !ok {
			p.add(path+".role", "unknown_role", fmt.Sprintf("unknown role %q", fb.Role), "name a built-in role, a role of this file or one made in the UI")
			continue
		}
		var subject string
		bad := false
		switch {
		case fb.User != "":
			u, found, uerr := p.e.Auth.UserByNameErr(fb.User)
			if uerr != nil {
				p.dbFail(uerr)
				continue
			}
			if !found && p.actor != nil {
				p.add(path+".user", "unknown_user", fmt.Sprintf("the user %q does not exist: create the user first", fb.User),
					"a file set in the UI names only accounts that exist; a file on disk may wait for one")
				bad = true
			} else if !found {
				pos := p.f.Pos(path + ".user")
				p.res.Pending = append(p.res.Pending, Pending{Kind: "user", Name: fb.User, Line: pos.Line, Column: pos.Column})
				bad = true
			} else {
				subject = rbac.UserSubject(u.ID)
			}
		case fb.Group != "":
			prov, _, _ := strings.Cut(fb.Group, ":")
			st, found := p.postProv[prov]
			if !found || st.kind != idp.KindOIDC {
				p.add(path+".group", "unknown_provider", fmt.Sprintf("unknown login provider %q", prov), "define it under providers, or set it up in the UI first")
				bad = true
			} else if g, n, ok := strings.Cut(fb.Group, ":"); ok {
				subject = rbac.GroupSubject(g, n)
			}
		case fb.DiscordRole != "":
			st, found := p.postProv[idp.DiscordID]
			if !found || st.kind != idp.KindDiscord {
				p.add(path+".discordRole", "unknown_provider", "no Discord login provider is defined", "define a provider of kind discord, or set it up in the UI first")
				bad = true
			} else {
				subject = rbac.DiscordSubject(st.guild, fb.DiscordRole)
			}
		default:
			bad = true // reported by the static check
		}
		scope, sok := p.scopeOf(path+".scope", fb.Scope)
		if bad || !sok {
			continue
		}
		if role.ID == rbac.RoleSuperAdmin && scope.Kind != rbac.ScopeAll {
			p.add(path+".scope", "super_admin_scope", "Super admin can only be bound with scope all", "")
			continue
		}
		key := bindingKey(role.ID, subject, scope)
		cur, found := existing[key]
		if !found && p.hasDeadServer(scope) {
			// a tombstone grants nothing and is never written into a new binding
			if scope = p.withoutDeadServers(scope); scope.Kind == rbac.ScopeServers && len(scope.Servers) == 0 {
				continue
			}
			key = bindingKey(role.ID, subject, scope)
			cur, found = existing[key]
		}
		if seen[key] {
			p.add(path, "duplicate", "this binding appears twice in the file", "")
			continue
		}
		seen[key] = true
		switch {
		case found && cur.Managed:
			kept[cur.ID] = true
		case found && fb.Adopt:
			kept[cur.ID] = true
			p.bindOps = append(p.bindOps, bindOp{adopt: true, id: cur.ID, role: role, subject: subject, scope: scope})
		case found:
			p.add(path, "binding_conflict", fmt.Sprintf("an identical binding of %s was made in the UI", role.Name),
				"delete it in the UI, or add adopt: true to this entry to hand it to the file")
		default:
			p.bindOps = append(p.bindOps, bindOp{add: true, role: role, subject: subject, scope: scope})
		}
	}
	for _, b := range p.bsBefore {
		if b.Managed && !kept[b.ID] {
			role := p.rolesBefore[b.RoleID]
			p.bindOps = append(p.bindOps, bindOp{id: b.ID, role: role, subject: b.Subject, scope: b.Scope})
		}
	}
}

// planTokenBindings: API tokens bound to a role that leaves the file lose that binding, in the same transaction as the
// role; a token left with no binding is revoked. A token never keeps a role in the file alive.
func (p *plan) planTokenBindings() {
	gone := map[int64]bool{}
	for _, bo := range p.bindOps {
		if !bo.add && !bo.adopt {
			gone[bo.id] = true
		}
	}
	touched := map[string]*tokenRef{}
	var order []string
	roleOf := map[string][]string{}
	for _, op := range p.roleOps {
		if op.action != "delete" {
			continue
		}
		for _, b := range p.bsBefore {
			if b.RoleID != op.role.ID || !strings.HasPrefix(b.Subject, rbac.TokenPrefix) || gone[b.ID] {
				continue
			}
			p.bindOps = append(p.bindOps, bindOp{id: b.ID, role: op.role, subject: b.Subject, scope: b.Scope, token: true})
			id := strings.TrimPrefix(b.Subject, rbac.TokenPrefix)
			if touched[id] == nil {
				ref := tokenRef{id: id, name: id}
				t, ok, terr := p.e.Auth.TokenByID(id)
				p.dbFail(terr)
				if ok {
					ref.name = t.Name
					if u, ok := p.e.Auth.UserByID(t.OwnerID); ok {
						ref.owner = u.Username
					}
				}
				touched[id] = &ref
				order = append(order, id)
			}
			roleOf[id] = append(roleOf[id], op.role.Name)
		}
	}
	if len(order) == 0 {
		return
	}
	left := map[string]int{}
	for _, b := range p.postBindings() {
		if strings.HasPrefix(b.Subject, rbac.TokenPrefix) {
			left[strings.TrimPrefix(b.Subject, rbac.TokenPrefix)]++
		}
	}
	var parts []string
	for _, id := range order {
		ref := *touched[id]
		label := fmt.Sprintf("%q", ref.name)
		if ref.owner != "" {
			label += " (" + ref.owner + ")"
		}
		if left[id] == 0 {
			p.tokenRevoke = append(p.tokenRevoke, ref)
			label += " revoked: no binding is left"
		} else {
			label += " keeps its other bindings"
		}
		p.tokenHit = append(p.tokenHit, ref)
		parts = append(parts, label)
	}
	p.res.Warnings = append(p.res.Warnings, Problem{Line: 1, Column: 1, Path: "roles", Code: "token_bindings_removed",
		Message: "roles left the file, so the binding of API tokens to them went: " + strings.Join(parts, "; ")})
}

// hasDeadServer: the scope names a server that was deleted (its retired id stays in bindings made before).
func (p *plan) hasDeadServer(sc rbac.Scope) bool {
	for _, id := range sc.Servers {
		if _, live := p.serverNames[id]; !live {
			return true
		}
	}
	return false
}

func (p *plan) withoutDeadServers(sc rbac.Scope) rbac.Scope {
	var live []string
	for _, id := range sc.Servers {
		if _, ok := p.serverNames[id]; ok {
			live = append(live, id)
		}
	}
	sc.Servers = live
	return rbac.NormalizeScope(sc)
}

func (p *plan) scopeOf(path string, fs Scope) (rbac.Scope, bool) {
	sc := rbac.Scope{Kind: fs.Kind}
	ok := true
	switch fs.Kind {
	case rbac.ScopeServers:
		for j, name := range fs.Servers {
			id, state := p.resolveServer(name, fmt.Sprintf("%s.servers[%d]", path, j))
			if state == serverAbsent {
				p.add(fmt.Sprintf("%s.servers[%d]", path, j), "unknown_server", fmt.Sprintf("unknown server %q", name), "servers are created in the UI; names are case-insensitive")
				ok = false
				continue
			}
			sc.Servers = append(sc.Servers, id)
		}
	case rbac.ScopeTags:
		for j, t := range fs.Tags {
			if !p.knownTag(t) {
				p.add(fmt.Sprintf("%s.tags[%d]", path, j), "unknown_tag", fmt.Sprintf("unknown tag %q", t), "tag a server in serverTags of this file, or in the UI")
				ok = false
				continue
			}
			sc.Tags = append(sc.Tags, t)
		}
	case rbac.ScopeAll:
	default:
		return sc, false
	}
	return rbac.NormalizeScope(sc), ok
}

// ---- settings ----

func (p *plan) planSettings() {
	owned := []string{}
	s := p.f.Settings
	if s == nil {
		p.owners = owned
		return
	}
	if s.LocalLogin != nil {
		owned = append(owned, SettingLocalLogin)
		off := !*s.LocalLogin
		cur, lerr := p.e.Auth.LocalLoginOffErr()
		p.dbFail(lerr)
		if off != cur {
			p.localOff = &off
		}
	}
	if s.IdentifierRetentionDays != nil {
		owned = append(owned, SettingRetention)
		if cur := p.e.retentionDays(); cur != *s.IdentifierRetentionDays {
			v := *s.IdentifierRetentionDays
			p.retention = &v
		}
	}
	if s.PublicURL != "" {
		u, _ := idp.ParsePublicURL(s.PublicURL)
		switch {
		case p.actor != nil:
			p.add("settings.publicUrl", "public_url_upload", "a file set in the UI cannot set the public URL",
				"the public URL decides where logins are sent: put it in a file on disk (-config), or start with -public-url")
		case p.e.PublicURLFlag != "" && u != p.e.PublicURLFlag:
			p.add("settings.publicUrl", "public_url_flag", "-public-url is set and differs from this value", "remove publicUrl from the file, or the flag")
		case p.e.IDP.PublicURL != u:
			pos := p.f.Pos("settings.publicUrl")
			p.res.Warnings = append(p.res.Warnings, Problem{Line: pos.Line, Column: pos.Column, Path: "settings.publicUrl", Code: "restart_required",
				Message: "the public URL is read at start: restart the commander for this value to take effect"})
		}
	}
	p.owners = owned
}

func (e *Engine) retentionDays() int { return RetentionDays(e.DB) }

// ---- checks on the state after the change ----

func (p *plan) checkRoleUse() {
	for _, op := range p.roleOps {
		if op.action != "delete" {
			continue
		}
		n := 0
		for _, b := range p.bsBefore {
			if b.RoleID != op.role.ID {
				continue
			}
			gone := false
			for _, bo := range p.bindOps {
				if !bo.add && !bo.adopt && bo.id == b.ID {
					gone = true
				}
			}
			if !gone {
				n++
			}
		}
		if n > 0 {
			p.probs = append(p.probs, Problem{Line: 1, Column: 1, Code: "role_in_use", Path: "roles",
				Message: fmt.Sprintf("the role %q is no longer in the file but %d binding(s) made in the UI still use it", op.role.Name, n),
				Hint:    "remove those bindings in the UI first, or keep the role in the file"})
		}
	}
}

func (p *plan) postBindings() []rbac.Binding {
	removed := map[int64]bool{}
	for _, bo := range p.bindOps {
		if !bo.add && !bo.adopt {
			removed[bo.id] = true
		}
	}
	var out []rbac.Binding
	for _, b := range p.bsBefore {
		if !removed[b.ID] {
			out = append(out, b)
		}
	}
	for _, bo := range p.bindOps {
		if bo.add {
			out = append(out, rbac.Binding{RoleID: bo.role.ID, Subject: bo.subject, Scope: bo.scope, Managed: true})
		}
	}
	return out
}

func (p *plan) checkLockout() {
	// a count made of lookups the database did not answer is unknown, never 0: a 0 would skip the rule below
	before, err := rbac.CountSuperAdmins(p.bsBefore, p.e.Auth.CanLogInErr)
	if err != nil {
		p.dbFail(err)
		return
	}
	if before == 0 {
		return
	}
	localOff, err := p.e.Auth.LocalLoginOffErr()
	if err != nil {
		p.dbFail(err)
		return
	}
	if p.localOff != nil {
		localOff = *p.localOff
	}
	usable := func(id string) bool {
		st, ok := p.postProv[id]
		return ok && st.enabled && !st.identity && p.publicURL() != ""
	}
	after, err := rbac.CountSuperAdmins(p.postBindings(), func(id string) (bool, error) {
		f, err := p.e.Auth.LoginFactsOfErr(id)
		return f.CanLogInUnder(localOff, usable), err
	})
	if err != nil {
		p.dbFail(err)
		return
	}
	if after == 0 {
		p.probs = append(p.probs, Problem{Line: 1, Column: 1, Code: "lockout",
			Message: "this file would leave no Super admin who can log in",
			Hint:    "keep a direct Super admin binding for an account that can log in, and do not switch off local login or the provider it depends on"})
	}
}

func (p *plan) checkGroupSuperAdmin() {
	for _, b := range p.postBindings() {
		if !rbac.IsGroupSubject(b.Subject) {
			continue
		}
		role, ok := p.postRoles[b.RoleID]
		if !ok || !(b.RoleID == rbac.RoleSuperAdmin || p.e.RBAC.HoldsAllSuperAdmin(role.Perms)) {
			continue
		}
		path := p.findBindingPath(b)
		p.add(path, "group_super_admin", "Super admin (or a role with every Super admin permission) cannot be bound to a group or Discord role",
			"bind it to a user instead: whoever controls a group at the provider must never be able to hold it")
	}
}

func (p *plan) findBindingPath(b rbac.Binding) string {
	for i, fb := range p.f.Bindings {
		if fb.Group != "" && b.Subject == "group:"+fb.Group || fb.DiscordRole != "" && strings.HasSuffix(b.Subject, ":"+fb.DiscordRole) && strings.HasPrefix(b.Subject, "discord:") {
			if r, ok := p.roleByName(fb.Role); ok && r.ID == b.RoleID {
				return fmt.Sprintf("bindings[%d]", i)
			}
		}
	}
	return "bindings"
}

// checkActor applies the grant ceiling when an account uploaded the file: it may not give what it does not hold,
// nor remove what it could not give, nor take away its own access to this page.
func (p *plan) checkActor() {
	a := p.actor
	if a == nil {
		return
	}
	rb := p.e.RBAC
	forbidden := func(path, what string) {
		p.add(path, "forbidden_grant", "you may not "+what+": it is more than your own access allows", "a Super admin, or someone who holds all of it, has to upload this file")
	}
	if len(p.roleOps)+len(p.bindOps) > 0 && !a.Can(rbac.RBACManage, "", nil) {
		p.add("version", "forbidden_grant", "this file changes roles or bindings, which needs rbac.manage as well as auth.manage", "a Super admin, or someone who holds both, has to upload it")
	}
	manage := func(path, subject string) {
		if uid, ok := strings.CutPrefix(subject, "user:"); ok && !rb.MayManage(a, uid) {
			forbidden(path, "change the access of an account that holds more than you do")
		}
	}
	for _, op := range p.roleOps {
		path := fmt.Sprintf("roles[%d]", op.idx)
		if op.action == "delete" {
			continue
		}
		if op.role.RequireTwoFactor != op.old.RequireTwoFactor {
			for _, b := range p.bsBefore {
				if b.RoleID == op.role.ID {
					manage(path+".requireTwoFactor", b.Subject)
				}
			}
		}
		direct := false
		for _, b := range p.bsBefore {
			direct = direct || (b.RoleID == op.role.ID && !rbac.IsGroupSubject(b.Subject))
		}
		holder := a
		if direct {
			holder = a.DirectOnly()
		}
		had := map[rbac.Perm]bool{}
		for _, perm := range op.old.Perms {
			had[perm] = true
		}
		now := map[rbac.Perm]bool{}
		for _, perm := range op.role.Perms {
			now[perm] = true
			if !had[perm] && !rb.HoldsEverywhere(holder, perm) {
				forbidden(path+".permissions", "grant the permission "+string(perm))
			}
		}
		for perm := range had {
			if !now[perm] && !rb.HoldsEverywhere(holder, perm) {
				forbidden(path+".permissions", "remove the permission "+string(perm))
			}
		}
		if op.role.RequireTwoFactor != op.old.RequireTwoFactor && !a.HoldsDirectSuperAdmin() {
			forbidden(path+".requireTwoFactor", "change the two-factor requirement of a role")
		}
	}
	for _, bo := range p.bindOps {
		if bo.token {
			// the binding goes with its role, but the owner of the token loses access: the uploader needs the same
			// ceiling over the owner as over a user whose binding is removed
			tok, found, terr := p.e.Auth.TokenByID(strings.TrimPrefix(bo.subject, rbac.TokenPrefix))
			p.dbFail(terr)
			if !found || !rb.MayManage(a, tok.OwnerID) {
				forbidden("roles", "remove the binding of an API token whose owner holds more than you do")
			}
			continue
		}
		manage(p.bindingPathOf(bo), bo.subject) // an adopted binding too: the file takes it from the UI, where only a holder of more could remove it
		switch {
		case bo.add:
			if err := rb.CheckBindingRole(a, bo.subject, p.postRoles[bo.role.ID], bo.scope); err != nil {
				forbidden(p.bindingPathOf(bo), "grant this binding")
			}
		case bo.adopt:
			// the role as the file leaves it: its full permission set is judged, as for a new binding
			r := bo.role
			if pr, ok := p.postRoles[r.ID]; ok {
				r = pr
			}
			if r.ID != "" && !rb.MayGrant(a, r, bo.scope) {
				forbidden(p.bindingPathOf(bo), "adopt a binding that grants more than you hold")
			}
		case !bo.adopt:
			if bo.role.ID != "" && !rb.MayGrant(a, bo.role, bo.scope) {
				forbidden("bindings", "remove a binding that grants more than you hold")
			}
		}
	}
	for _, op := range p.provOps {
		if op.action == "delete" {
			// the same rule as deleting it in the UI: every linked account is disabled, so the uploader must be
			// allowed to manage each of them
			ids, err := p.e.Auth.ProviderUsersOf(op.id)
			p.dbFail(err)
			if err == nil && !rb.MayManageAll(a, ids) {
				forbidden("providers", "delete a provider that an account holding more than you do is linked to")
			}
			continue
		}
		path := fmt.Sprintf("providers[%d]", op.idx)
		if (op.identity || op.action == "create" || op.enabled) && !rb.MayGrantProvider(a, op.id) {
			forbidden(path, "change this provider: group bindings of it grant more than you hold")
		}
	}
	for _, op := range p.tagOps {
		if !a.Can(rbac.ServersTags, "", nil) {
			forbidden("serverTags", "change server tags")
			break
		}
		_ = op
	}
	// the uploader keeps its own way back to this page
	after := p.postBindings()
	for i := range after {
		_ = i
	}
	for _, perm := range []rbac.Perm{rbac.AuthManage, rbac.RBACManage} {
		if !rb.ActorKeeps(a, perm, p.bsBefore, after, p.rolesBefore, p.postRoles) {
			p.probs = append(p.probs, Problem{Line: 1, Column: 1, Code: "lockout", Message: "this file would take your own " + string(perm) + " away", Hint: "keep a binding that gives you access"})
		}
	}
}

func (p *plan) bindingPathOf(bo bindOp) string {
	for i, fb := range p.f.Bindings {
		if r, ok := p.roleByName(fb.Role); ok && r.ID == bo.role.ID {
			return fmt.Sprintf("bindings[%d]", i)
		}
	}
	return "bindings"
}

// ---- execution ----

func (p *plan) execute(commit bool) (post func(), err error) {
	e := p.e
	tx, err := e.DB.DB.Begin()
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			tx.Rollback()
		}
	}()
	var (
		subjects      []string
		grew          bool
		tagIDs        []string
		changedProvs  []string
		removedProvs  []string
		roleSubjects  []string
		localLoginOff bool
	)
	aud := func(a audit.Entry) error {
		a.Actor, a.ActorID = audit.ConfigActor, p.actorID()
		return e.Audit.AddTx(tx, a)
	}
	change := func(kind, action, name string) {
		p.res.Changes = append(p.res.Changes, Change{kind, action, name})
	}

	// providers first: a binding may name its groups
	for _, op := range p.provOps {
		switch op.action {
		case "create":
			if _, err = e.IDP.CreateTx(tx, op.in, Owner, op.enabled); err != nil {
				return nil, fmt.Errorf("provider %s: %w", op.id, err)
			}
			if err = aud(audit.Entry{Action: audit.ProviderCreate, Target: op.id, Detail: op.in.Kind}); err != nil {
				return nil, err
			}
			change("provider", "create", op.id)
		case "update", "adopt":
			in := op.in
			in.Enabled = &op.enabled
			if err = e.IDP.UpdateTx(tx, op.id, in, Owner); err != nil {
				return nil, fmt.Errorf("provider %s: %w", op.id, err)
			}
			detail := "settings"
			if op.action == "adopt" {
				detail = "adopted by the config file"
			}
			if err = aud(audit.Entry{Action: audit.ProviderUpdate, Target: op.id, Detail: detail}); err != nil {
				return nil, err
			}
			change("provider", op.action, op.id)
			changedProvs = append(changedProvs, op.id)
		case "delete":
			if err = e.IDP.DeleteTx(tx, op.id); err != nil {
				return nil, err
			}
			if err = aud(audit.Entry{Action: audit.ProviderDelete, Target: op.id, Detail: "left the config file"}); err != nil {
				return nil, err
			}
			change("provider", "delete", op.id)
			removedProvs = append(removedProvs, op.id)
		}
	}
	// bindings that go, before the roles they use
	for _, bo := range p.bindOps {
		if !bo.add && !bo.adopt {
			if err = rbac.DeleteBindingTx(tx, bo.id); err != nil {
				return nil, err
			}
			if err = aud(audit.Entry{Action: audit.BindingRemove, Target: bo.subject, Detail: bo.role.Name + " " + bo.scope.Kind}); err != nil {
				return nil, err
			}
			change("binding", "delete", bo.role.Name+" -> "+bo.subject)
			subjects = append(subjects, bo.subject)
		}
	}
	for _, op := range p.roleOps {
		switch op.action {
		case "create":
			if err = rbac.InsertRoleTx(tx, op.role, Owner); err != nil {
				return nil, fmt.Errorf("role %s: %w", op.role.Name, err)
			}
			if err = aud(audit.Entry{Action: audit.RoleCreate, Target: op.role.Name, Detail: op.role.ID}); err != nil {
				return nil, err
			}
			change("role", "create", op.role.Name)
		case "update", "adopt":
			if err = rbac.UpdateRoleTx(tx, op.role, Owner); err != nil {
				return nil, fmt.Errorf("role %s: %w", op.role.Name, err)
			}
			detail := op.role.ID
			if op.action == "adopt" {
				detail = "adopted by the config file"
			}
			if err = aud(audit.Entry{Action: audit.RoleUpdate, Target: op.role.Name, Detail: detail}); err != nil {
				return nil, err
			}
			if op.role.RequireTwoFactor != op.old.RequireTwoFactor {
				if err = aud(audit.Entry{Action: audit.RoleTwoFactor, Target: op.role.Name, Detail: map[bool]string{true: "on", false: "off"}[op.role.RequireTwoFactor]}); err != nil {
					return nil, err
				}
			}
			change("role", op.action, op.role.Name)
			if !samePerms(op.old.Perms, op.role.Perms) || op.role.RequireTwoFactor != op.old.RequireTwoFactor {
				roleSubjects = append(roleSubjects, op.role.ID)
				if len(op.role.Perms) > len(op.old.Perms) || !subset(op.role.Perms, op.old.Perms) {
					grew = true
				}
			}
		}
	}
	for _, bo := range p.bindOps {
		switch {
		case bo.add:
			if _, err = rbac.InsertBindingTx(tx, bo.role.ID, bo.subject, bo.scope, Owner); err != nil {
				return nil, err
			}
			if err = aud(audit.Entry{Action: audit.BindingAdd, Target: bo.subject, Detail: bo.role.Name + " " + bo.scope.Kind}); err != nil {
				return nil, err
			}
			change("binding", "create", bo.role.Name+" -> "+bo.subject)
			subjects = append(subjects, bo.subject)
			grew = true
		case bo.adopt:
			if err = rbac.SetBindingOwnerTx(tx, bo.id, Owner); err != nil {
				return nil, err
			}
			if err = aud(audit.Entry{Action: audit.BindingAdd, Target: bo.subject, Detail: bo.role.Name + " " + bo.scope.Kind + ": adopted by the config file"}); err != nil {
				return nil, err
			}
			change("binding", "adopt", bo.role.Name+" -> "+bo.subject)
		}
	}
	for _, op := range p.roleOps {
		if op.action == "delete" {
			if err = rbac.DeleteRoleTx(tx, op.role.ID); err != nil {
				return nil, err
			}
			if err = aud(audit.Entry{Action: audit.RoleDelete, Target: op.role.Name, Detail: "left the config file"}); err != nil {
				return nil, err
			}
			change("role", "delete", op.role.Name)
		}
	}
	for _, op := range p.tagOps {
		managed := op.action != "release"
		if err = e.Fleet.SetTagsTx(tx, op.id, op.tags, managed); err != nil {
			return nil, fmt.Errorf("server %s: %w", op.name, err)
		}
		detail := fmt.Sprintf("tags: %d (%s)", len(op.tags), op.action)
		if err = aud(audit.Entry{Action: audit.ServerUpdate, ServerID: op.id, Target: "tags", Detail: detail}); err != nil {
			return nil, err
		}
		change("tags", op.action, op.name)
		tagIDs = append(tagIDs, op.id)
	}
	if p.localOff != nil {
		if err = e.Auth.SetLocalLoginOffTx(tx, *p.localOff); err != nil {
			return nil, err
		}
		if err = aud(audit.Entry{Action: audit.LocalLoginSet, Detail: map[bool]string{true: "off", false: "on"}[*p.localOff]}); err != nil {
			return nil, err
		}
		change("setting", "update", SettingLocalLogin)
		localLoginOff = *p.localOff
	}
	if p.retention != nil {
		if _, err = tx.Exec(`INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, history.RetentionSetting, strconv.Itoa(*p.retention)); err != nil {
			return nil, err
		}
		if err = aud(audit.Entry{Action: audit.ConfigRetention, Target: SettingRetention, Detail: fmt.Sprintf("%d days", *p.retention)}); err != nil {
			return nil, err
		}
		change("setting", "update", SettingRetention)
	}
	// ownership of settings
	prev := p.prevOwned
	now := map[string]bool{}
	for _, k := range p.owners {
		now[k] = true
		if !prev[k] && !(k == SettingLocalLogin && p.localOff != nil) && !(k == SettingRetention && p.retention != nil) {
			if err = aud(audit.Entry{Action: audit.ConfigApply, Target: k, Detail: "now owned by the config file"}); err != nil {
				return nil, err
			}
			change("setting", "own", k)
		}
	}
	for k := range prev {
		if !now[k] {
			if err = aud(audit.Entry{Action: audit.ConfigApply, Target: k, Detail: "released: the value stays, the UI may change it"}); err != nil {
				return nil, err
			}
			change("setting", "release", k)
		}
	}
	sort.Strings(p.owners)
	if raw, _ := json.Marshal(p.owners); string(raw) != e.DB.Setting(SettingOwners) && (len(prev) != len(now) || !sameKeys(prev, now)) {
		if _, err = tx.Exec(`INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, SettingOwners, string(raw)); err != nil {
			return nil, err
		}
	}
	for _, t := range p.tokenRevoke {
		change("token", "revoke", t.name)
	}
	pinsChanged := false
	if raw, _ := json.Marshal(p.newRolePins); string(raw) != e.DB.Setting(SettingRolePins) && !(len(p.newRolePins) == 0 && e.DB.Setting(SettingRolePins) == "") {
		if _, err = tx.Exec(`INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, SettingRolePins, string(raw)); err != nil {
			return nil, err
		}
		pinsChanged = true
	}
	if raw, _ := json.Marshal(p.newPins); string(raw) != e.DB.Setting(SettingServerPins) && !(len(p.newPins) == 0 && e.DB.Setting(SettingServerPins) == "") {
		if _, err = tx.Exec(`INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, SettingServerPins, string(raw)); err != nil {
			return nil, err
		}
		pinsChanged = true
	}
	if p.lost != (lostPins{}) { // every name of the file has its pin now, or waits for its server
		if _, err = tx.Exec(`DELETE FROM settings WHERE key=?`, SettingLostPins); err != nil {
			return nil, err
		}
		pinsChanged = true
	}
	if !commit || (len(p.res.Changes) == 0 && !pinsChanged) {
		return nil, tx.Rollback()
	}
	if err = tx.Commit(); err != nil {
		if store.Unavailable(err) {
			// the commit may have gone through although the answer was lost: the services read again until it is
			// known, and what could grant access waits for that (rbac.Stale)
			e.RBAC.MarkStale()
		}
		return nil, err
	}

	// after the commit: the services re-read their state and end what the change touches. The commit is final: a
	// service that cannot re-read is reported, and the rest still runs (sessions end, accounts are disabled)
	if rerr := e.rebuildServices(); rerr != nil {
		log.Printf("config: the change is committed, but the services could not re-read it: %v", rerr)
		// fail closed: what the change took away is taken away in memory too, whatever else is stale; the Manager keeps
		// trying to rebuild the services from the database
		var gone []int64
		for _, bo := range p.bindOps {
			if !bo.add && !bo.adopt {
				gone = append(gone, bo.id)
			}
		}
		var deleted []string
		set := map[string]rbac.Role{}
		for _, op := range p.roleOps {
			if op.action == "delete" {
				deleted = append(deleted, op.role.ID)
			} else if op.action != "create" {
				set[op.role.ID] = op.role
			}
		}
		e.RBAC.ApplyCommittedRemovals(gone, deleted, set)
		p.res.Stale = true
		p.res.Warnings = append(p.res.Warnings, Problem{Line: 1, Column: 1, Code: "reload_failed",
			Message: "the change is committed, but the services could not re-read it: what it took away is already gone, the rest follows when they can be rebuilt (retried every few seconds)"})
	}
	for _, id := range roleSubjects {
		for _, b := range e.RBAC.BindingsOfRole(id) {
			subjects = append(subjects, b.Subject)
		}
	}
	return func() {
		for _, t := range p.tokenRevoke {
			// the committed change already took the token's bindings away: a token without a binding can do nothing,
			// so a failure here only leaves the row unrevoked; it is logged
			ok, err := e.Auth.RevokeToken(t.id)
			if err != nil {
				log.Printf("config: cannot revoke token %s: %v", t.id, err)
			}
			if ok {
				e.Audit.Add(audit.Entry{Actor: audit.ConfigActor, ActorID: p.actorID(), Action: audit.TokenRevoke, Target: t.name, Detail: "its role left the config file"})
			}
		}
		for _, id := range changedProvs {
			logIf("end the sessions of provider "+id, e.Auth.EndProviderSessions(id))
		}
		for _, id := range removedProvs {
			logIf("end the sessions of provider "+id, e.Auth.EndProviderSessions(id))
			names, err := e.Auth.DisableProviderAccounts(id)
			logIf("disable the accounts of provider "+id, err)
			for _, name := range names {
				e.Audit.Add(audit.Entry{Actor: audit.ConfigActor, ActorID: p.actorID(), Action: audit.UserDisable, Target: name, Detail: "provider " + id + " left the config file"})
			}
		}
		if p.localOff != nil && localLoginOff {
			logIf("end the local sessions", e.Auth.AfterLocalLoginOff())
		}
		if len(subjects) > 0 {
			e.RBAC.Notify(subjects, grew)
		}
		e.Fleet.ReloadTags(tagIDs)
	}, nil
}

// logIf logs a failed step that follows a committed change: the change stands, the step is retried by the person.
func logIf(what string, err error) {
	if err != nil {
		log.Printf("config: cannot %s: %v", what, err)
	}
}

func subset(a, b []rbac.Perm) bool {
	in := map[rbac.Perm]bool{}
	for _, x := range b {
		in[x] = true
	}
	for _, x := range a {
		if !in[x] {
			return false
		}
	}
	return true
}

func sameKeys(a, b map[string]bool) bool {
	if len(a) != len(b) {
		return false
	}
	for k := range a {
		if !b[k] {
			return false
		}
	}
	return true
}

// CheckSecrets resolves the secret references of the providers (the environment variable is set, the file is
// readable and not empty) without the database: what `-check-config` can say about secrets.
func (e *Engine) CheckSecrets(f *File, baseDir string) []Problem {
	p := &plan{e: e, f: f, base: baseDir}
	for i, fp := range f.Providers {
		p.secretOf(fmt.Sprintf("providers[%d]", i), fp)
	}
	return p.probs
}

// PublicURLOf reads settings.publicUrl of a file ("" when there is none or the file is not readable): the binary
// needs it before the services start, because -public-url decides the redirect URIs of the providers.
func PublicURLOf(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	f, _ := Parse(data)
	if f == nil || f.Settings == nil {
		return ""
	}
	u, err := idp.ParsePublicURL(f.Settings.PublicURL)
	if err != nil {
		return ""
	}
	return u
}
