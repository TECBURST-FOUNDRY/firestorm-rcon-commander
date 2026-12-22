// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package config

import (
	"errors"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
)

// Regression tests of the second security review of PR #55 (the configuration file). Each one started as a proof of
// concept that was red on b2ed772.

const kcFile = "version: 1\nproviders:\n  - id: kc\n    kind: oidc\n    name: KC\n    issuer: https://a.example\n    clientId: c\n    clientSecretFile: %s\n"

func kcWith(path string) string { return strings.Replace(kcFile, "%s", path, 1) }

// R2-m2: a secret rotated between the prefetch and the locked apply is noticed by the next poll.
func TestSecretRotatedBetweenPrefetchAndApplyIsReadAgain(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "secrets"), 0o700)
	sec := filepath.Join(dir, "secrets", "kc.secret")
	writeFile(t, sec, "old-secret\n", time.Now().Add(-time.Hour))
	path := filepath.Join(dir, "commander.yaml")
	writeFile(t, path, kcWith("secrets/kc.secret"), time.Now().Add(-time.Hour))
	m := e.manager(path)
	if st := m.Reload("start", nil, false); st.Error != nil {
		t.Fatalf("%+v", st.Error)
	}
	writeFile(t, sec, "new-secret-1\n", time.Now().Add(-30*time.Minute))
	if !m.changedOnDisk() {
		t.Fatal("the poll does not see the first rotation")
	}
	pre := m.PrefetchActive()
	writeFile(t, sec, "new-secret-2\n", time.Now()) // the host writes the final value while the reload waits for the lock
	m.ReloadWith("file change", nil, false, pre)
	if !m.changedOnDisk() {
		t.Fatal("the poll does not see that the applied secret is not the one on disk")
	}
	if st := m.Reload("file change", nil, false); st.Error != nil {
		t.Fatalf("%+v", st.Error)
	}
	if !e.ip.SecretEquals("kc", "new-secret-2") {
		t.Fatal("the commander keeps the stale secret")
	}
	if m.changedOnDisk() {
		t.Fatal("still a change after the re-read")
	}
}

// R2-m3: a prefetch that lacks a secret file (the config file changed while it was read) is refused under the locks,
// never read there; with the locks free the reload prefetches again and applies.
func TestPrefetchMissIsRefusedNotReadUnderTheLocks(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "secrets"), 0o700)
	writeFile(t, filepath.Join(dir, "secrets", "kc.secret"), "first\n", time.Now().Add(-time.Hour))
	writeFile(t, filepath.Join(dir, "secrets", "other.secret"), "second\n", time.Now().Add(-time.Hour))
	path := filepath.Join(dir, "commander.yaml")
	writeFile(t, path, kcWith("secrets/kc.secret"), time.Now().Add(-time.Hour))
	m := e.manager(path)
	if st := m.Reload("start", nil, false); st.Error != nil {
		t.Fatalf("%+v", st.Error)
	}
	pre := m.PrefetchActive()
	writeFile(t, path, kcWith("secrets/other.secret"), time.Now())
	st := m.ReloadWith("file change", nil, true, pre) // the caller holds the admin lock: nothing may be read here
	if st.Error == nil || len(st.Error.Problems) == 0 || st.Error.Problems[0].Code != "file_changed" {
		t.Fatalf("a prefetch miss under the lock: %+v", st.Error)
	}
	if e.ip.SecretEquals("kc", "second") {
		t.Fatal("the file was read under the locks")
	}
	if !m.changedOnDisk() {
		t.Fatal("the poll will not retry")
	}
	st = m.ReloadWith("file change", nil, false, pre) // no lock held: prefetch again, once
	if st.Error != nil || !e.ip.SecretEquals("kc", "second") {
		t.Fatalf("the retry did not apply: %+v", st.Error)
	}
}

// R2-m3: a prefetch made for another kind of file (an upload judged as the host, or the reverse) is a miss too.
func TestPrefetchOfAnotherKindIsAMiss(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "secrets"), 0o700)
	writeFile(t, filepath.Join(dir, "secrets", "kc.secret"), "first\n", time.Now())
	f, _ := Parse([]byte(kcWith("secrets/kc.secret")))
	pre := e.eng.Prefetch(f, dir, true) // restricted: made for an upload
	_, ps := e.eng.RunWith(f, dir, nil, true, pre)
	if len(ps) == 0 || ps[0].Code != "file_changed" {
		t.Fatalf("%v", ps)
	}
}

func rotateFixture(t *testing.T) (*env, *Manager, string, func() bool) {
	e := newEnv(t)
	u := e.user("alice")
	path := filepath.Join(e.dir, "commander.yaml")
	writeFile(t, path, "version: 1\nroles:\n  - name: Looker\n    permissions: [servers.view, log.view]\nbindings:\n  - role: Looker\n    user: alice\n    scope: {kind: all}\n", time.Now().Add(-time.Hour))
	m := e.manager(path)
	if st := m.Reload("start", nil, false); st.Error != nil {
		t.Fatalf("%+v", st.Error)
	}
	can := func() bool { return e.rb.Principal(u.ID, u.Username).Can(rbac.LogView, "", nil) }
	if !can() {
		t.Fatal("setup: alice cannot view logs")
	}
	e.eng.RetryDelays = []time.Duration{0, 0}
	return e, m, path, can
}

// R2-m4: a failed re-read after the commit is retried; a revoked account does not keep its access in memory.
func TestReloadFailedIsRetriedAndRevocationIsEnforced(t *testing.T) {
	t.Parallel()
	e, m, path, can := rotateFixture(t)
	calls := 0
	e.eng.ReloadServices = func() error {
		calls++
		if calls <= 2 {
			return errors.New("disk I/O error")
		}
		if err := e.rb.ReloadHeld(); err != nil {
			return err
		}
		return e.ip.Reload()
	}
	writeFile(t, path, "version: 1\nroles:\n  - name: Looker\n    permissions: [servers.view, log.view]\n", time.Now())
	st := m.Reload("SIGHUP", nil, false)
	if can() {
		t.Fatal("alice keeps log.view after her binding was committed away")
	}
	if st.Error != nil {
		t.Fatalf("the retry succeeded but the status is failed: %+v", st.Error)
	}
}

// R2-m4: when the re-read keeps failing, the memory is cut back to what was committed, the status stays failed and the
// retry of the poll rebuilds the services.
func TestReloadFailedStaysFailedUntilTheServicesAreRebuilt(t *testing.T) {
	t.Parallel()
	e, m, path, can := rotateFixture(t)
	fails := true
	e.eng.ReloadServices = func() error {
		if fails {
			return errors.New("disk I/O error")
		}
		if err := e.rb.ReloadHeld(); err != nil {
			return err
		}
		return e.ip.Reload()
	}
	writeFile(t, path, "version: 1\nroles:\n  - name: Looker\n    permissions: [servers.view, log.view]\n", time.Now())
	st := m.Reload("SIGHUP", nil, false)
	if can() {
		t.Fatal("alice keeps log.view in memory although the removal is committed")
	}
	if st.Error == nil || st.Error.Problems[0].Code != "reload_failed" {
		t.Fatalf("the status does not say failed: %+v", st.Error)
	}
	m.RetryServices() // still failing
	if m.Status().Error == nil {
		t.Fatal("the status cleared although the rebuild failed")
	}
	fails = false
	m.RetryServices()
	if st := m.Status(); st.Error != nil {
		t.Fatalf("the status stays failed after the rebuild: %+v", st.Error)
	}
	if can() {
		t.Fatal("alice can view logs after the rebuild")
	}
	// a reload that follows a failed rebuild does not plan from the stale snapshot
	if st := m.Reload("SIGHUP", nil, false); st.Error != nil || can() {
		t.Fatalf("%+v", st.Error)
	}
}

// R2-m8: the uploader is written only after the file was renamed into place.
func TestUploaderIsNotWrittenWhenTheRenameFails(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	m := e.manager("")
	first := e.uploader("mgr", rbac.AuthManage, rbac.RBACManage)
	second := e.uploader("mgr2", rbac.AuthManage, rbac.RBACManage)
	if _, ps, err := m.Set([]byte("version: 1\n"), first, false); err != nil || len(ps) != 0 {
		t.Fatalf("%v %v", ps, err)
	}
	// the stored name cannot be replaced: the rename fails
	stored := filepath.Join(e.dir, StoredFile)
	os.Remove(stored)
	os.Mkdir(stored, 0o700)
	os.WriteFile(filepath.Join(stored, "x"), []byte("x"), 0o600)
	if _, _, err := m.Set([]byte("version: 1\nsettings:\n  identifierRetentionDays: 9\n"), second, false); err == nil {
		t.Fatal("the rename should have failed")
	}
	if got := e.st.Setting(SettingUploader); got != first.UserID {
		t.Fatalf("the uploader is %q after a failed rename, want the previous one", got)
	}
}

// R2-m8: when the setting cannot be written after the rename, the old file is put back (or removed when there was none).
func TestFailedUploaderWriteRestoresTheOldFile(t *testing.T) {
	t.Parallel()
	storetest.SkipOnPostgres(t, "makes a write fail with a SQLite trigger")
	e := newEnv(t)
	m := e.manager("")
	first := e.uploader("mgr", rbac.AuthManage, rbac.RBACManage)
	second := e.uploader("mgr2", rbac.AuthManage, rbac.RBACManage)
	stored := filepath.Join(e.dir, StoredFile)
	deny := func() {
		for _, ev := range []string{"INSERT", "UPDATE"} {
			if _, err := e.st.DB.Exec(`CREATE TRIGGER deny_uploader_` + strings.ToLower(ev) + ` BEFORE ` + ev + ` ON settings WHEN NEW.key='` + SettingUploader + `' BEGIN SELECT RAISE(ABORT,'denied'); END`); err != nil {
				t.Fatal(err)
			}
		}
	}
	// no file before: the failed upload leaves none
	deny()
	if _, _, err := m.Set([]byte("version: 1\n"), first, false); err == nil {
		t.Fatal("the setting write should have failed")
	}
	if _, err := os.Stat(stored); err == nil {
		t.Fatal("the new file stays although the uploader could not be stored")
	}
	e.st.DB.Exec(`DROP TRIGGER deny_uploader_insert`)
	e.st.DB.Exec(`DROP TRIGGER deny_uploader_update`)
	if _, ps, err := m.Set([]byte("version: 1\n"), first, false); err != nil || len(ps) != 0 {
		t.Fatalf("%v %v", ps, err)
	}
	// a file before: it is restored
	deny()
	if _, _, err := m.Set([]byte("version: 1\nsettings:\n  identifierRetentionDays: 9\n"), second, false); err == nil {
		t.Fatal("the setting write should have failed")
	}
	b, _ := os.ReadFile(stored)
	if string(b) != "version: 1\n" {
		t.Fatalf("the stored file is %q", b)
	}
	if got := e.st.Setting(SettingUploader); got != first.UserID {
		t.Fatalf("the uploader is %q", got)
	}
}

// R2-m9: the host switches a stored upload back to host authority: the file is then applied as the host.
func TestSwitchBackToHostMode(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	m := e.manager("")
	up := e.uploader("mgr", rbac.AuthManage, rbac.RBACManage)
	if _, ps, err := m.Set([]byte("version: 1\n"), up, false); err != nil || len(ps) != 0 {
		t.Fatalf("%v %v", ps, err)
	}
	if !m.Status().Uploaded {
		t.Fatal("the status does not say that the stored file is an upload")
	}
	if err := m.UseHostAuthority(); err != nil {
		t.Fatal(err)
	}
	if e.st.Setting(SettingUploader) != "" || m.Status().Uploaded {
		t.Fatal("still an upload")
	}
	if err := m.UseHostAuthority(); !errors.Is(err, ErrNotUploaded) {
		t.Fatalf("a second switch: %v", err)
	}
}

// redactFn is Redact (the review's leak forms all go through it).
var redactFn = Redact
