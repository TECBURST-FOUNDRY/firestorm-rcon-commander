// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package config

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/audit"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/history"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
)

// StoredFile is the name of the file the UI stores in the data directory.
const StoredFile = "config.yaml"

// ErrReadOnly: a file given with -config is the source, the UI does not replace it.
var ErrReadOnly = errors.New("config: the file comes from -config and is read-only here")

// Manager owns the source of the configuration (the -config file, or the one stored by the UI), applies it at start
// and again on SIGHUP, on request and when the file changes, and remembers the last error. A file with problems is
// never applied: what was applied last keeps running.
type Manager struct {
	Engine *Engine
	// DataDir holds the file stored by the UI (config.yaml).
	DataDir string
	// FlagPath is -config ("" = not given).
	FlagPath string
	// PollEvery is how often the file's modification time is looked at (default 5 s); PendingEvery how often waiting
	// bindings (users that did not exist) are tried again (default 30 s).
	PollEvery, PendingEvery time.Duration
	// Lock takes the lock of the admin changes (users, roles, bindings) and returns its release; the commander's
	// UI routes hold the same lock, so a reload and an admin change are never interleaved. nil = none.
	Lock func() func()

	run sync.Mutex // one reload at a time

	mu       sync.Mutex
	status   Status
	sig      string   // modification signature of the file and its secret files at the last read
	secrets  []string // secret files the last good file references
	lastHash string
	lastGood *File // the last file that was applied, parsed (what a refused or broken file can fall back to)
	stale    bool  // a change is committed that the services could not re-read yet
}

// ErrNotUploaded: the stored file is not an upload (it is the -config file, or the host put it there).
var ErrNotUploaded = errors.New("config: the stored file is not an upload")

// StatusError is the last file that was refused.
type StatusError struct {
	At       time.Time `json:"at"`
	Trigger  string    `json:"trigger"`
	Problems []Problem `json:"problems"`
}

// Status is what the UI shows.
type Status struct {
	// Source is "flag" (-config), "ui" (stored by the UI) or "none".
	Source   string `json:"source"`
	Path     string `json:"path,omitempty"`
	ReadOnly bool   `json:"readOnly"`
	Hash     string `json:"hash,omitempty"`
	// AppliedAt is when the content last changed the running config; CheckedAt when it was last read.
	AppliedAt *time.Time   `json:"appliedAt"`
	CheckedAt *time.Time   `json:"checkedAt"`
	Trigger   string       `json:"trigger,omitempty"`
	Changes   int          `json:"changes"`
	Pending   []Pending    `json:"pending"`
	Warnings  []Problem    `json:"warnings"`
	Error     *StatusError `json:"error"`
	// Uploaded: the file in use was set in the UI and runs with the grants of the account that uploaded it.
	Uploaded bool `json:"uploaded"`
}

func (m *Manager) pollEvery() time.Duration {
	if m.PollEvery > 0 {
		return m.PollEvery
	}
	return 5 * time.Second
}

func (m *Manager) pendingEvery() time.Duration {
	if m.PendingEvery > 0 {
		return m.PendingEvery
	}
	return 30 * time.Second
}

func (m *Manager) storedPath() string { return filepath.Join(m.DataDir, StoredFile) }

// ActiveFile is the file in use: -config, else the file the UI stored, else "".
func (m *Manager) ActiveFile() string {
	if m.FlagPath != "" {
		return m.FlagPath
	}
	if _, err := os.Stat(m.storedPath()); err == nil {
		return m.storedPath()
	}
	return ""
}

func (m *Manager) source() (src, path string) {
	switch {
	case m.FlagPath != "":
		return "flag", m.FlagPath
	case m.ActiveFile() != "":
		return "ui", m.storedPath()
	}
	return "none", ""
}

// Status returns a copy of the current status.
func (m *Manager) Status() Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.status
	st.Source, st.Path = m.source()
	if st.Source != "flag" {
		st.Path = ""
	}
	st.ReadOnly = st.Source == "flag"
	st.Uploaded = st.Source == "ui" && m.uploaderID() != ""
	if st.Pending == nil {
		st.Pending = []Pending{}
	}
	if st.Warnings == nil {
		st.Warnings = []Problem{}
	}
	return st
}

// Current returns the text of the file in use.
func (m *Manager) Current() ([]byte, error) {
	p := m.ActiveFile()
	if p == "" {
		return nil, os.ErrNotExist
	}
	return os.ReadFile(p)
}

// Start applies the file once and then watches it until ctx ends: SIGHUP, a change of the file's modification time
// (and that of the secret files it names), and a retry of bindings that wait for users. A bad file at start is
// logged and shown; the commander starts with what the database holds.
func (m *Manager) Start(ctx context.Context) {
	logBrokenState(m.Engine.DB)
	m.Reload("start", nil, false)
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	go func() {
		defer signal.Stop(hup)
		poll := time.NewTicker(m.pollEvery())
		defer poll.Stop()
		pend := time.NewTicker(m.pendingEvery())
		defer pend.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-hup:
				m.Reload("SIGHUP", nil, false)
			case <-poll.C:
				m.RetryServices()
				if m.changedOnDisk() {
					m.Reload("file change", nil, false)
				}
			case <-pend.C:
				m.mu.Lock()
				waiting := len(m.status.Pending) > 0 && m.status.Error == nil
				m.mu.Unlock()
				if waiting {
					m.Reload("waiting users", nil, false)
				}
			}
		}
	}()
}

// fileSig is the modification time and size of one file.
func fileSig(p string) string {
	if fi, err := os.Stat(p); err == nil {
		return fmt.Sprintf("%s:%d:%d;", p, fi.ModTime().UnixNano(), fi.Size())
	}
	return p + ":-;"
}

// signature is the modification time and size of the file and its secret files.
func (m *Manager) signature(path string, secrets []string) string {
	var b strings.Builder
	for _, p := range append([]string{path}, secrets...) {
		b.WriteString(fileSig(p))
	}
	return b.String()
}

// readSignature is the signature of what was actually read: the config file's (taken before it was read) and the
// secret files' as the prefetch recorded them. A file that changed after it was read then differs from it at the next
// poll, so a secret rotated between the prefetch and the apply is read again.
func readSignature(cfgSig string, secrets []string, pre *Prefetched) string {
	var b strings.Builder
	b.WriteString(cfgSig)
	for _, p := range secrets {
		if r, ok := pre.files[p]; ok && r.sig != "" {
			b.WriteString(r.sig)
		} else {
			b.WriteString(fileSig(p))
		}
	}
	return b.String()
}

func (m *Manager) changedOnDisk() bool {
	_, path := m.source()
	if path == "" {
		return false
	}
	m.mu.Lock()
	secrets, old := m.secrets, m.sig
	m.mu.Unlock()
	return m.signature(path, secrets) != old
}

func (m *Manager) lock() func() {
	if m.Lock == nil {
		return func() {}
	}
	return m.Lock()
}

// Reload reads the file and applies it. trigger says why ("start", "SIGHUP", "file change", "button"); actor is
// the account that asked (nil: a file on disk acts with host authority, a stored upload with the grants its
// uploader holds now); lockHeld says the caller already holds the admin lock.
func (m *Manager) Reload(trigger string, actor *rbac.Principal, lockHeld bool) Status {
	return m.ReloadWith(trigger, actor, lockHeld, nil)
}

// PrefetchActive reads the file in use and its secret files without any lock: a caller that holds the admin lock
// passes the result to ReloadWith, so no read of the disk happens under a lock. It is never nil.
func (m *Manager) PrefetchActive() *Prefetched {
	return m.prefetchActive(m.Status().Uploaded)
}

// prefetchActive reads for a file that runs as an upload (restricted) or as the host.
func (m *Manager) prefetchActive(restricted bool) *Prefetched {
	src, path := m.source()
	empty := &Prefetched{restricted: restricted, base: filepath.Dir(path), files: map[string]secretRead{}}
	if path == "" {
		return empty
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return empty
	}
	f, ps := Parse(data)
	if len(ps) > 0 {
		return empty
	}
	_ = src
	return m.Engine.Prefetch(f, filepath.Dir(path), restricted)
}

// ReloadWith is Reload with the secret files read ahead (nil: read them now, before a lock is taken). A prefetch that
// no longer fits the file is never made good under the locks: with the locks free (lockHeld false) the locks are
// released, the files are read again and the reload tried once more; else the reload is refused with file_changed and
// the poll tries again.
func (m *Manager) ReloadWith(trigger string, actor *rbac.Principal, lockHeld bool, pre *Prefetched) Status {
	if pre == nil {
		pre = m.PrefetchActive()
	}
	st, miss := m.reloadOnce(trigger, actor, lockHeld, pre)
	if miss && !lockHeld {
		st, miss = m.reloadOnce(trigger, actor, false, m.PrefetchActive())
	}
	if miss {
		m.failChanged(trigger)
		return m.Status()
	}
	return st
}

func (m *Manager) reloadOnce(trigger string, actor *rbac.Principal, lockHeld bool, pre *Prefetched) (Status, bool) {
	// lock order everywhere: the admin lock, then m.run (the routes hold the admin lock before they call in)
	if !lockHeld {
		defer m.lock()()
	}
	m.run.Lock()
	defer m.run.Unlock()
	src, path := m.source()
	if path == "" {
		return m.Status(), false
	}
	if !m.rebuildStale() {
		return m.Status(), false // what an earlier change committed is not in the services yet: nothing is planned on it
	}
	cfgSig := fileSig(path)
	data, err := os.ReadFile(path)
	base := filepath.Dir(path)
	if err != nil {
		m.fail(trigger, path, src, []Problem{{Line: 0, Code: "read", Message: "cannot read the file: " + errText(err)}}, nil, "")
		return m.Status(), false
	}
	if actor == nil && src == "ui" {
		var bad []Problem
		if actor, bad = m.uploader(); len(bad) > 0 {
			m.fail(trigger, path, src, bad, data, "")
			return m.Status(), false
		}
	}
	res, ps, secrets := m.apply(data, base, actor, true, pre)
	if hasProblem(ps, "file_changed") {
		return Status{}, true
	}
	if secrets != nil {
		m.mu.Lock()
		m.secrets = secrets
		m.mu.Unlock()
	}
	m.mu.Lock()
	sigSecrets := m.secrets
	m.mu.Unlock()
	sig := readSignature(cfgSig, sigSecrets, pre)
	if len(ps) > 0 {
		m.fail(trigger, path, src, ps, data, sig)
		return m.Status(), false
	}
	m.ok(trigger, path, data, res, sig)
	return m.Status(), false
}

func hasProblem(ps []Problem, code string) bool {
	for _, p := range ps {
		if p.Code == code {
			return true
		}
	}
	return false
}

// failChanged records that a reload could not read a consistent file. The signature is cleared, so the poll reads
// again at its next tick.
func (m *Manager) failChanged(trigger string) {
	now := time.Now()
	p := fileChangedProblem()
	p.Hint = "the next check reads it again"
	m.mu.Lock()
	m.sig = ""
	m.status.Error = &StatusError{At: now, Trigger: trigger, Problems: []Problem{p}}
	m.status.CheckedAt = &now
	m.mu.Unlock()
	log.Printf("config: %s", p.Message)
}

// rebuildStale makes the services re-read the database when an earlier change is committed but not loaded yet. It
// reports whether the services are current. The caller holds the admin lock and m.run.
func (m *Manager) rebuildStale() bool {
	m.mu.Lock()
	stale := m.stale
	m.mu.Unlock()
	if !stale {
		return true
	}
	if err := m.Engine.RBAC.WithLock(m.Engine.reloadOnce); err != nil {
		log.Printf("config: the services still cannot re-read the committed change: %v", err)
		return false
	}
	m.mu.Lock()
	m.stale = false
	if m.status.Error != nil && len(m.status.Error.Problems) > 0 && m.status.Error.Problems[0].Code == "reload_failed" {
		m.status.Error = nil
	}
	var warns []Problem
	for _, w := range m.status.Warnings {
		if w.Code != "reload_failed" {
			warns = append(warns, w)
		}
	}
	m.status.Warnings = warns
	m.mu.Unlock()
	log.Printf("config: the services re-read the committed change")
	return true
}

// RetryServices is the retry of the poll: after a committed change the services could not re-read, it rebuilds them
// from the database until that succeeds; the status stays failed until then.
func (m *Manager) RetryServices() {
	m.mu.Lock()
	stale := m.stale
	m.mu.Unlock()
	if !stale {
		return
	}
	defer m.lock()()
	m.run.Lock()
	defer m.run.Unlock()
	m.rebuildStale()
}

func (m *Manager) uploaderID() string {
	id, _, _ := m.Engine.DB.SettingErr(SettingUploader)
	return id
}

// uploaderIDErr is uploaderID with the database error: an unreadable setting is not "the host put the file there"
// (that would apply the file without the grant ceiling of the account that uploaded it).
func (m *Manager) uploaderIDErr() (string, error) {
	id, _, err := m.Engine.DB.SettingErr(SettingUploader)
	return id, err
}

// uploader is the account that uploaded the stored file, with the grants it holds now. nil, nil: the file was not
// uploaded (the host put it there). A file whose uploader is gone, disabled or no longer holds auth.manage is refused:
// the last good state stays, and a Super admin can upload the file again to take it over.
func (m *Manager) uploader() (*rbac.Principal, []Problem) {
	id, err := m.uploaderIDErr()
	if err != nil {
		return nil, []Problem{{Line: 1, Column: 1, Code: "database", Message: "the database did not answer: the file was not applied",
			Hint: "the commander tries again; nothing was changed"}}
	}
	if id == "" {
		return nil, nil
	}
	refuse := func(code, why string) (*rbac.Principal, []Problem) {
		return nil, []Problem{{Line: 1, Column: 1, Code: code, Message: why,
			Hint: "a Super admin, or another account that holds auth.manage, uploads the file again to take it over"}}
	}
	u, ok, err := m.Engine.Auth.UserByIDErr(id)
	if err != nil {
		return refuse("database", "the database did not answer: the file was not applied")
	}
	if !ok {
		return refuse("uploader_gone", "the account that uploaded this file no longer exists")
	}
	if u.Disabled {
		return refuse("uploader_disabled", fmt.Sprintf("the account %s that uploaded this file is disabled", u.Username))
	}
	p := m.Engine.RBAC.Principal(u.ID, u.Username)
	if !p.Can(rbac.AuthManage, "", nil) {
		return refuse("uploader_no_access", fmt.Sprintf("the account %s that uploaded this file no longer holds auth.manage", u.Username))
	}
	return p, nil
}

func errText(err error) string {
	var pe *os.PathError
	if errors.As(err, &pe) {
		return pe.Err.Error()
	}
	return err.Error()
}

// apply parses and runs a file; secrets lists the secret files it references after a clean parse (nil: it did not
// parse). The caller decides when that list replaces the one the poll watches: a refused upload must not.
func (m *Manager) apply(data []byte, base string, actor *rbac.Principal, commit bool, pre *Prefetched) (*Result, []Problem, []string) {
	f, ps := Parse(data)
	if len(ps) > 0 {
		return nil, ps, nil
	}
	res, ps := m.Engine.RunWith(f, base, actor, commit, pre)
	return res, ps, append([]string{}, secretFiles(f, base)...)
}

func secretFiles(f *File, base string) []string {
	var out []string
	for _, p := range f.Providers {
		if p.ClientSecretFile != "" {
			if filepath.IsAbs(p.ClientSecretFile) {
				out = append(out, p.ClientSecretFile)
			} else {
				out = append(out, filepath.Join(base, p.ClientSecretFile))
			}
		}
	}
	return out
}

func hashOf(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:6])
}

func (m *Manager) fail(trigger, path, src string, ps []Problem, data []byte, sig string) {
	now := time.Now()
	m.mu.Lock()
	if sig == "" {
		sig = m.signature(path, m.secrets)
	}
	m.sig = sig
	for _, p := range ps {
		if p.Code == "database" || p.Code == "apply" {
			// not the file's fault: the poll must try again although the file did not change (the message says
			// "the commander tries again"), or a removal of access in the file would never take effect
			m.sig = ""
			break
		}
	}
	prev := m.status.Error
	m.status.Error = &StatusError{At: now, Trigger: trigger, Problems: ps}
	m.status.CheckedAt = &now
	m.mu.Unlock()
	name := filepath.Base(path)
	for _, p := range ps {
		log.Printf("config: %s", p.String(name))
	}
	log.Printf("config: %s refused (%d problem(s)): the last good configuration keeps running", name, len(ps))
	if prev == nil || prev.Problems[0] != ps[0] || len(prev.Problems) != len(ps) {
		m.Engine.Audit.Add(audit.Entry{Actor: audit.ConfigActor, Action: audit.ConfigRejected, Target: name,
			Detail: fmt.Sprintf("%s: %d problem(s), first: %s", trigger, len(ps), ps[0].String(name))})
	}
}

func (m *Manager) ok(trigger, path string, data []byte, res *Result, sig string) {
	now := time.Now()
	hash := hashOf(data)
	good, _ := Parse(data)
	m.mu.Lock()
	m.lastGood = good
	m.sig = sig
	if hash != m.lastHash || len(res.Changes) > 0 || m.status.AppliedAt == nil {
		m.status.AppliedAt, m.status.Trigger, m.status.Changes = &now, trigger, len(res.Changes)
	}
	m.lastHash, m.status.Hash = hash, hash
	m.status.CheckedAt = &now
	m.status.Pending, m.status.Warnings, m.status.Error = res.Pending, res.Warnings, nil
	if res.Stale { // committed, but not in the services: the status says failed until the rebuild succeeded
		m.stale = true
		m.status.Error = &StatusError{At: now, Trigger: trigger, Problems: []Problem{{Line: 1, Column: 1, Code: "reload_failed",
			Message: "the change is committed, but the services could not re-read it: it is retried every few seconds"}}}
	}
	m.mu.Unlock()
	for _, p := range res.Pending {
		log.Printf("config: %s:%d:%d: waiting for the %s %q, which does not exist yet", filepath.Base(path), p.Line, p.Column, p.Kind, p.Name)
	}
	for _, w := range res.Warnings {
		log.Printf("config: %s", w.String(filepath.Base(path)))
	}
	if len(res.Changes) > 0 {
		log.Printf("config: %s applied (%s): %d change(s)", filepath.Base(path), trigger, len(res.Changes))
	}
}

// secretBase is where relative secret files are read from: next to the -config file, else the data directory.
func (m *Manager) secretBase() string {
	if m.FlagPath != "" {
		return filepath.Dir(m.FlagPath)
	}
	return m.DataDir
}

// PrefetchUpload parses a file set in the UI and reads its secret files without any lock, for Validate and Set.
func (m *Manager) PrefetchUpload(data []byte) *Prefetched { return m.prefetchUpload(data, true) }

func (m *Manager) prefetchUpload(data []byte, restricted bool) *Prefetched {
	f, ps := Parse(data)
	if len(ps) > 0 {
		return nil
	}
	return m.Engine.Prefetch(f, m.secretBase(), restricted)
}

// Validate checks a file against the live state without writing anything (the UI's "check").
func (m *Manager) Validate(data []byte, actor *rbac.Principal, lockHeld bool) (*Result, []Problem) {
	return m.ValidateWith(data, actor, lockHeld, nil)
}

// ValidateWith is Validate with the secret files read ahead.
func (m *Manager) ValidateWith(data []byte, actor *rbac.Principal, lockHeld bool, pre *Prefetched) (*Result, []Problem) {
	f, ps := Parse(data)
	if len(ps) > 0 {
		return nil, ps
	}
	if pre == nil {
		pre = m.Engine.Prefetch(f, m.secretBase(), actor != nil)
	}
	if !lockHeld {
		defer m.lock()()
	}
	return m.Engine.RunWith(f, m.secretBase(), actor, false, pre)
}

// Set validates a file pasted or uploaded in the UI, applies it and stores it as the active file, remembering the
// account that uploaded it. With -config set the UI cannot replace the file (ErrReadOnly). Nothing is stored (and
// nothing watched changes) unless the apply succeeded.
func (m *Manager) Set(data []byte, actor *rbac.Principal, lockHeld bool) (*Result, []Problem, error) {
	return m.SetWith(data, actor, lockHeld, nil)
}

// SetWith is Set with the secret files read ahead.
func (m *Manager) SetWith(data []byte, actor *rbac.Principal, lockHeld bool, pre *Prefetched) (*Result, []Problem, error) {
	if m.FlagPath != "" {
		return nil, nil, ErrReadOnly
	}
	if pre == nil {
		pre = m.prefetchUpload(data, actor != nil)
	}
	if !lockHeld {
		defer m.lock()()
	}
	m.run.Lock()
	defer m.run.Unlock()
	if !m.rebuildStale() {
		return nil, []Problem{{Line: 1, Column: 1, Code: "reload_failed", Message: "an earlier change is committed but the services could not re-read it yet: try again in a few seconds"}}, nil
	}
	res, ps, secrets := m.apply(data, m.DataDir, actor, true, pre)
	if len(ps) > 0 {
		return res, ps, nil
	}
	tmp, err := os.CreateTemp(m.DataDir, ".config-*.yaml")
	if err != nil {
		return res, nil, err
	}
	defer func() { _ = os.Remove(tmp.Name()) }() // gone already when it was renamed
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return res, nil, err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return res, nil, err
	}
	if err := tmp.Close(); err != nil {
		return res, nil, err
	}
	uploader := ""
	if actor != nil {
		uploader = actor.UserID
	}
	// the file first, then the uploader: a rename that fails leaves both as they were, and an uploader that cannot be
	// written puts the old file back, so the stored file never runs as someone else's upload
	stored := m.storedPath()
	old, oldErr := os.ReadFile(stored)
	if err := os.Rename(tmp.Name(), stored); err != nil {
		return res, nil, err
	}
	if err := m.Engine.DB.SetSetting(SettingUploader, uploader); err != nil {
		m.restoreStored(stored, old, oldErr == nil)
		return res, nil, err
	}
	m.mu.Lock()
	m.secrets = secrets
	m.mu.Unlock()
	m.ok("UI", stored, data, res, readSignature(fileSig(stored), secrets, pre))
	return res, nil, nil
}

// restoreStored puts the previously stored file back (or removes the new one when there was none).
func (m *Manager) restoreStored(stored string, old []byte, had bool) {
	if !had {
		if err := os.Remove(stored); err != nil {
			log.Printf("config: cannot remove the file that could not be stored: %v", err)
		}
		return
	}
	tmp, err := os.CreateTemp(m.DataDir, ".config-*.yaml")
	if err == nil {
		defer func() { _ = os.Remove(tmp.Name()) }() // gone already when it was renamed
		if err = tmp.Chmod(0o600); err == nil {
			if _, err = tmp.Write(old); err == nil {
				if err = tmp.Close(); err == nil {
					err = os.Rename(tmp.Name(), stored)
				}
			}
		}
		_ = tmp.Close() // closed already when all went well
	}
	if err != nil {
		log.Printf("config: cannot restore the previously stored file: %v", err)
	}
}

// PrefetchHostMode reads the stored file's secret files for a file that runs as the host (UseHostAuthority).
func (m *Manager) PrefetchHostMode() *Prefetched { return m.prefetchActive(false) }

// UseHostAuthority switches the file stored in the data directory back to host authority: from then on it is
// applied as a file the host put there (no uploader, no grant ceiling of an account). The caller holds the admin lock
// and reloads afterwards. ErrNotUploaded when the file is not an upload.
func (m *Manager) UseHostAuthority() error {
	id, err := m.uploaderIDErr()
	if err != nil {
		return err
	}
	if m.FlagPath != "" || id == "" || m.ActiveFile() == "" {
		return ErrNotUploaded
	}
	return m.Engine.DB.SetSetting(SettingUploader, "")
}

// Owns says whether the file owns a setting now (the UI refuses to change it).
//
// A list that cannot be read (the database does not answer, or the value is broken: BrokenStateError) reads as "owned":
// the careful answer, the UI then refuses the change.
func (m *Manager) Owns(setting string) bool {
	owned, _ := m.OwnsErr(setting)
	return owned
}

// OwnsErr is Owns that also says why the list could not be read.
func (m *Manager) OwnsErr(setting string) (bool, error) {
	owned, err := OwnedSettings(m.Engine.DB)
	return err != nil || owned[setting], err
}

// Owned lists the settings the file owns.
func (m *Manager) Owned() []string {
	out := []string{}
	owned, err := OwnedSettings(m.Engine.DB)
	if err != nil { // as Owns
		return []string{SettingRetention, SettingLocalLogin}
	}
	for k := range owned {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// BrokenOwners is the settings key of the list of what the file owns when it cannot be read, else "": every setting then
// counts as owned, and no change of the file helps.
func (m *Manager) BrokenOwners() string {
	_, err := OwnedSettings(m.Engine.DB)
	var broken *BrokenStateError
	if errors.As(err, &broken) {
		return broken.Key
	}
	return ""
}

// RetentionDays is the identifier retention in days (0 = keep forever).
func RetentionDays(db *store.Store) int {
	n, _ := strconv.Atoi(db.Setting(history.RetentionSetting))
	return n
}

// SetRetention stores the retention set in the UI (the caller checked that the file does not own it).
func (m *Manager) SetRetention(days int) error {
	if days < 0 || days > history.MaxRetentionDays {
		return errors.New("config: retention out of range")
	}
	return m.Engine.DB.SetSetting(history.RetentionSetting, strconv.Itoa(days))
}
