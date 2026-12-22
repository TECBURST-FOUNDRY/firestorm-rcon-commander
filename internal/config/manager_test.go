// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package config

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/audit"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
)

func (e *env) manager(flagPath string) *Manager {
	return &Manager{Engine: e.eng, DataDir: e.dir, FlagPath: flagPath, PollEvery: 10 * time.Millisecond, PendingEvery: 20 * time.Millisecond}
}

func (e *env) hasRole(name string) bool {
	for _, r := range e.rb.Roles() {
		if r.Name == name {
			return true
		}
	}
	return false
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if ok() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out: %s", what)
}

const roleFile = "version: 1\nroles:\n  - name: %s\n    permissions: [servers.view]\n"

func writeFile(t *testing.T, path, content string, mtime time.Time) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	os.Chtimes(path, mtime, mtime)
}

func TestManagerAppliesAtStartAndKeepsTheLastGoodConfigOnABadFile(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	path := filepath.Join(e.dir, "commander.yaml")
	t0 := time.Now().Add(-time.Hour)
	writeFile(t, path, strings.Replace(roleFile, "%s", "Good", 1), t0)
	m := e.manager(path)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.Start(ctx)
	if !e.hasRole("Good") || m.Status().Error != nil || m.Status().Source != "flag" || !m.Status().ReadOnly {
		t.Fatalf("%+v", m.Status())
	}

	// a bad file: rejected with its line, the last good state keeps running, the error is shown
	writeFile(t, path, "version: 1\nroles:\n  - name: Bad\n    permissions: [servers.fly]\n", t0.Add(time.Minute))
	waitFor(t, "error status", func() bool { return m.Status().Error != nil })
	st := m.Status()
	if len(st.Error.Problems) != 1 || st.Error.Problems[0].Line != 4 || !strings.Contains(st.Error.Problems[0].Message, "servers.fly") {
		t.Fatalf("%+v", st.Error)
	}
	if !e.hasRole("Good") || e.hasRole("Bad") {
		t.Fatal("the bad file changed the running config")
	}
	// the status is set before the audit row is written: wait for the row
	waitFor(t, "audit row for the rejected file", func() bool {
		for _, r := range e.auditRows() {
			if r.Action == audit.ConfigRejected {
				return true
			}
		}
		return false
	})

	// a fixed file clears the error
	writeFile(t, path, strings.Replace(roleFile, "%s", "Better", 1), t0.Add(2*time.Minute))
	waitFor(t, "applied", func() bool { return e.hasRole("Better") && m.Status().Error == nil })
	if e.hasRole("Good") {
		t.Fatal("the old role is left")
	}
}

func TestManagerReloadsOnFileChange(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	path := filepath.Join(e.dir, "commander.yaml")
	t0 := time.Now().Add(-time.Hour)
	writeFile(t, path, strings.Replace(roleFile, "%s", "A", 1), t0)
	m := e.manager(path)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.Start(ctx)
	writeFile(t, path, strings.Replace(roleFile, "%s", "B", 1), t0.Add(time.Minute))
	waitFor(t, "reload on change", func() bool { return e.hasRole("B") && m.Status().Trigger == "file change" })
	if m.Status().Trigger != "file change" {
		t.Fatalf("trigger %q", m.Status().Trigger)
	}
}

func TestManagerReloadFromTheButtonWorks(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	path := filepath.Join(e.dir, "commander.yaml")
	writeFile(t, path, strings.Replace(roleFile, "%s", "A", 1), time.Now().Add(-time.Hour))
	m := e.manager(path)
	m.PollEvery = time.Hour // else the watcher may apply the new file before the button does
	m.Start(context.Background())
	writeFile(t, path, strings.Replace(roleFile, "%s", "B", 1), time.Now().Add(-time.Hour))
	st := m.Reload("button", nil, false)
	if st.Error != nil || !e.hasRole("B") || st.Trigger != "button" {
		t.Fatalf("%+v", st)
	}
}

func TestManagerWaitingBindingsApplyWhenTheUserAppears(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	path := filepath.Join(e.dir, "commander.yaml")
	writeFile(t, path, "version: 1\nbindings:\n  - role: Viewer\n    user: late\n    scope: {kind: all}\n", time.Now().Add(-time.Hour))
	m := e.manager(path)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.Start(ctx)
	if p := m.Status().Pending; len(p) != 1 || p[0].Name != "late" {
		t.Fatalf("%+v", m.Status().Pending)
	}
	u := e.user("late")
	waitFor(t, "waiting binding applied", func() bool { return len(e.rb.BindingsOf(rbac.UserSubject(u.ID))) == 1 })
	waitFor(t, "pending cleared", func() bool { return len(m.Status().Pending) == 0 })
}

func TestManagerSetInTheUIStoresTheFileWith0600(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	m := e.manager("")
	if st := m.Status(); st.Source != "none" || st.ReadOnly {
		t.Fatalf("%+v", st)
	}
	// invalid: nothing stored, nothing applied, errors with lines
	res, ps, err := m.Set([]byte("version: 1\nroles:\n  - name: X\n    permisions: []\n"), nil, false)
	if err != nil || len(ps) != 1 || ps[0].Line != 4 || res != nil && len(res.Changes) != 0 {
		t.Fatalf("%v %v %+v", err, ps, res)
	}
	if _, err := os.Stat(filepath.Join(e.dir, "config.yaml")); err == nil {
		t.Fatal("an invalid file was stored")
	}
	// valid
	_, ps, err = m.Set([]byte(strings.Replace(roleFile, "%s", "FromUI", 1)), nil, false)
	if err != nil || len(ps) != 0 {
		t.Fatalf("%v %v", err, ps)
	}
	fi, err := os.Stat(filepath.Join(e.dir, "config.yaml"))
	if err != nil || fi.Mode().Perm() != 0o600 || !e.hasRole("FromUI") {
		t.Fatalf("%v %v", err, fi)
	}
	if st := m.Status(); st.Source != "ui" || st.ReadOnly || st.Hash == "" {
		t.Fatalf("%+v", st)
	}
	// a refused change (lockout) is not stored either: the stored file stays the last good one
	e.dropAdminSuperAdmin()
	b := e.user("boss")
	m.Set([]byte("version: 1\nbindings:\n  - role: Super admin\n    user: boss\n    scope: {kind: all}\n"), nil, false)
	_ = b
	_, ps, _ = m.Set([]byte("version: 1\n"), nil, false)
	if len(ps) == 0 || ps[0].Code != "lockout" {
		t.Fatalf("%v", ps)
	}
	cur, _ := m.Current()
	if !strings.Contains(string(cur), "boss") {
		t.Fatalf("the stored file is not the last good one:\n%s", cur)
	}
	// a restart reads the stored file
	m2 := e.manager("")
	m2.Start(context.Background())
	if m2.Status().Source != "ui" {
		t.Fatalf("%+v", m2.Status())
	}
}

func TestManagerFlagFileIsReadOnly(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	path := filepath.Join(e.dir, "commander.yaml")
	writeFile(t, path, "version: 1\n", time.Now())
	m := e.manager(path)
	m.Start(context.Background())
	_, _, err := m.Set([]byte("version: 1\n"), nil, false)
	if err != ErrReadOnly {
		t.Fatalf("%v", err)
	}
	if _, err := os.Stat(filepath.Join(e.dir, "config.yaml")); err == nil {
		t.Fatal("stored a file next to -config")
	}
}

func TestAFileChangeOnDiskEndsTheSessionsOfWhoLostAccess(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.user("alice")
	path := filepath.Join(e.dir, "commander.yaml")
	t0 := time.Now().Add(-time.Hour)
	writeFile(t, path, "version: 1\nbindings:\n  - role: Viewer\n    user: alice\n    scope: {kind: all}\n", t0)
	m := e.manager(path)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.Start(ctx)
	tok, _, err := e.au.Login("10.0.0.1", "alice", "a-long-enough-pass")
	if err != nil || !e.au.Valid(tok) {
		t.Fatalf("login: %v", err)
	}
	writeFile(t, path, "version: 1\n", t0.Add(time.Minute)) // the binding leaves the file on disk
	waitFor(t, "the session to end", func() bool { return !e.au.Valid(tok) })
	if m.Status().Trigger != "file change" && m.Status().Trigger != "waiting users" {
		t.Logf("trigger %q", m.Status().Trigger)
	}
}
