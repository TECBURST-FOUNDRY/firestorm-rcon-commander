// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/audit"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/fleet"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
)

// Regression tests of the security review of PR #55 that need no HTTP layer.

// m1: a path outside the secrets directory, a missing file and a link that leads out all get the same answer, and
// a path outside is never looked at.
func TestUploadSecretFileAnswersAreAlike(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	root := filepath.Join(dir, "secrets")
	os.MkdirAll(root, 0o700)
	outside := filepath.Join(dir, "outside")
	os.WriteFile(outside, []byte("x"), 0o600)
	os.Symlink(outside, filepath.Join(root, "link"))
	var got []string
	for _, f := range []string{outside, filepath.Join(dir, "missing"), "/etc/passwd", "/proc/999999/environ", filepath.Join(root, "missing"), filepath.Join(root, "link"), filepath.Join(root, "..", "outside")} {
		_, why := readSecretFile(f, root)
		got = append(got, why)
	}
	for _, g := range got {
		if g != msgSecretOutside {
			t.Fatalf("answers: %q", got)
		}
	}
}

// m2: the secret files are read before the RBAC lock is taken.
func TestSecretFilesAreReadBeforeTheLocks(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	f, _ := Parse([]byte(fmt.Sprintf("version: 1\nproviders:\n  - id: kc\n    kind: oidc\n    name: KC\n    issuer: https://a.example\n    clientId: c\n    clientSecretFile: %s\n", e.secretFile("s3"))))
	pre := e.eng.Prefetch(f, e.dir, false)
	// the file is gone when the run happens: the run uses what was read ahead, and takes no lock for the read
	os.Remove(filepath.Join(e.dir, "secret"))
	if _, ps := e.eng.RunWith(f, e.dir, nil, true, pre); len(ps) != 0 {
		t.Fatalf("%v", ps)
	}
	if !e.ip.SecretEquals("kc", "s3") {
		t.Fatal("not the prefetched secret")
	}
}

// m4: a failed reload after the commit is reported, and what follows the commit still runs.
func TestReloadFailureAfterCommitStillRunsPostCommit(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.user("alice")
	e.eng.ReloadServices = func() error { return errors.New("boom") }
	ended := 0
	e.rb.OnChange = func(users []string) { ended++ }
	res, ps := e.run("version: 1\nroles:\n  - name: Looker\n    permissions: [servers.view]\nbindings:\n  - role: Looker\n    user: alice\n    scope: {kind: all}\n")
	if len(ps) != 0 {
		t.Fatalf("a committed change was reported as refused: %v", ps)
	}
	if len(res.Changes) != 2 {
		t.Fatalf("%+v", res.Changes)
	}
	warned := false
	for _, w := range res.Warnings {
		warned = warned || (w.Code == "reload_failed" && !strings.Contains(w.Message, "nothing was changed"))
	}
	if !warned {
		t.Fatalf("no warning: %+v", res.Warnings)
	}
	_ = u
	if ended == 0 {
		t.Fatal("the post-commit hooks did not run (the sessions of the account stay)")
	}
}

// m5: a refused upload leaves the poll's list of secret files alone.
func TestRefusedUploadKeepsThePollSignature(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	m := e.manager("")
	if _, ps, err := m.Set([]byte("version: 1\n"), nil, false); err != nil || len(ps) != 0 {
		t.Fatalf("%v %v", ps, err)
	}
	m.mu.Lock()
	before, sig := append([]string{}, m.secrets...), m.sig
	m.mu.Unlock()
	file := "version: 1\nproviders:\n  - id: kc\n    kind: oidc\n    name: KC\n    issuer: https://a.example\n    clientId: c\n    clientSecretFile: secrets/kc.secret\nbindings:\n  - role: Nope\n    user: alice\n    scope: {kind: all}\n"
	if _, ps, _ := m.Set([]byte(file), e.uploader("mgr", rbac.AuthManage, rbac.RBACManage), false); len(ps) == 0 {
		t.Fatal("not refused")
	}
	m.mu.Lock()
	after, sig2 := m.secrets, m.sig
	m.mu.Unlock()
	if strings.Join(after, ",") != strings.Join(before, ",") || sig != sig2 {
		t.Fatalf("the refused upload changed what the poll watches: %v -> %v", before, after)
	}
	if m.changedOnDisk() {
		t.Fatal("the poll now sees a change and reloads as the host")
	}
}

// m3: the account that uploaded the file is on the rows of its changes.
func TestUploadRowsCarryTheUploaderID(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	actor := e.uploader("mgr", rbac.AuthManage, rbac.RBACManage, rbac.ServersView)
	if ps := e.runAs(actor, "version: 1\nroles:\n  - name: Looker\n    permissions: [servers.view]\n"); len(ps) != 0 {
		t.Fatal(ps)
	}
	rows := e.auditBy(audit.ConfigActor)
	if len(rows) == 0 {
		t.Fatal("no rows")
	}
	for _, r := range rows {
		if r.ActorID != actor.UserID {
			t.Fatalf("row %s: actor id %q", r.Action, r.ActorID)
		}
	}
	// a file on disk has no uploader
	e.mustRun("version: 1\nroles:\n  - name: Other\n    permissions: [servers.view]\n")
	for _, r := range e.auditBy(audit.ConfigActor) {
		if r.Target == "Other" && r.ActorID != "" {
			t.Fatalf("host row has actor id %q", r.ActorID)
		}
	}
}

// I3: the pin survives a rename in both directions, and a deleted server frees the name again.
func TestServerPinFollowsTheServerNotTheName(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	eu := e.server("EU One")
	us := e.server("US One", "us")
	src := "version: 1\nserverTags:\n  - server: EU One\n    tags: [eu]\n"
	e.mustRun(src)
	e.eng.Fleet.Update(eu, patchName("EU Old"))
	e.eng.Fleet.Update(us, patchName("EU One"))
	res, ps := e.run(src)
	if len(ps) != 0 {
		t.Fatal(ps)
	}
	renamed := false
	for _, w := range res.Warnings {
		renamed = renamed || (w.Code == "server_renamed" && w.Line == 3)
	}
	if !renamed {
		t.Fatalf("no rename warning: %+v", res.Warnings)
	}
	if in, _ := e.fl.Get(us); len(in.Config().Tags) != 1 || in.Config().Tags[0] != "us" {
		t.Fatalf("US One: %v", in.Config().Tags)
	}
	if in, _ := e.fl.Get(eu); len(in.Config().Tags) != 1 || in.Config().Tags[0] != "eu" {
		t.Fatalf("EU Old lost its tags: %v", in.Config().Tags)
	}
	// the file follows the rename: the new name resolves to the same server and is pinned
	res, ps = e.run("version: 1\nserverTags:\n  - server: EU Old\n    tags: [eu]\n")
	if len(ps) != 0 || len(res.Warnings) != 0 {
		t.Fatalf("%v %+v", ps, res.Warnings)
	}
	// the pinned server is deleted: the entry is a tombstone (R2-I1, replaces "the name is looked up again"). It applies to
	// no server, is reported, and a new server that takes the name never inherits it, on this run or any later one.
	if err := e.fl.Remove(eu); err != nil {
		t.Fatal(err)
	}
	res = e.mustRun("version: 1\nserverTags:\n  - server: EU Old\n    tags: [eu]\n")
	if len(res.Pending) != 0 || len(res.Warnings) != 1 || res.Warnings[0].Code != "server_deleted" || res.Warnings[0].Line != 3 {
		t.Fatalf("not reported as deleted: %+v", res)
	}
	again := e.server("EU Old")
	for i := 0; i < 2; i++ {
		res = e.mustRun("version: 1\nserverTags:\n  - server: EU Old\n    tags: [eu]\n")
		if in, _ := e.fl.Get(again); len(in.Config().Tags) != 0 {
			t.Fatalf("run %d: the new server inherited the entry: %v", i, in.Config().Tags)
		}
		if len(res.Warnings) != 1 || res.Warnings[0].Code != "server_deleted" {
			t.Fatalf("run %d: %+v", i, res.Warnings)
		}
	}
	// the file no longer names it: the pin goes, the name is free for a new entry
	e.mustRun("version: 1\n")
	e.mustRun("version: 1\nserverTags:\n  - server: EU Old\n    tags: [eu]\n")
	if in, _ := e.fl.Get(again); len(in.Config().Tags) != 1 {
		t.Fatalf("a new entry after the old one was removed: %v", in.Config().Tags)
	}
}

// I3: the stored pins hold the ids only of names the file still uses.
func TestServerPinsAreDroppedWithTheEntry(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.server("EU One")
	e.mustRun("version: 1\nserverTags:\n  - server: EU One\n    tags: [eu]\n")
	if !strings.Contains(e.st.Setting(SettingServerPins), "eu one") {
		t.Fatalf("pins: %q", e.st.Setting(SettingServerPins))
	}
	e.mustRun("version: 1\n")
	if strings.Contains(e.st.Setting(SettingServerPins), "eu one") {
		t.Fatalf("pins: %q", e.st.Setting(SettingServerPins))
	}
}

func patchName(n string) fleet.Patch { return fleet.Patch{Name: &n} }

// The review's parser abuse inputs (alias bomb, deep nesting, many keys and problems) stay fast and bounded.
func TestYAMLAbuseStaysFast(t *testing.T) {
	t.Parallel()
	var deepBlock strings.Builder
	for i := 0; i < 5000; i++ {
		deepBlock.WriteString(strings.Repeat(" ", i+1) + "a:\n")
	}
	cases := map[string]string{
		"deep flow":     "version: 1\nroles: " + strings.Repeat("[", 120000) + strings.Repeat("]", 120000) + "\n",
		"deep block":    "version: 1\nsettings:\n" + deepBlock.String()[:250000],
		"alias bomb":    "a: &a [x,x,x,x,x,x,x,x,x,x]\nb: &b [*a,*a,*a,*a,*a,*a,*a,*a,*a,*a]\nc: &c [*b,*b,*b,*b,*b,*b,*b,*b,*b,*b]\nd: &d [*c,*c,*c,*c,*c,*c,*c,*c,*c,*c]\ne: &e [*d,*d,*d,*d,*d,*d,*d,*d,*d,*d]\nf: &f [*e,*e,*e,*e,*e,*e,*e,*e,*e,*e]\ng: [*f,*f,*f,*f,*f,*f,*f,*f,*f,*f]\nversion: 1\n",
		"many keys":     "version: 1\nroles:\n" + strings.Repeat("  - {name: x, permissions: [servers.view], zz: 1}\n", 5000),
		"many problems": "version: 1\nbindings:\n" + strings.Repeat("  - {role: \"\", scope: {kind: q}}\n", 7000),
	}
	for name, doc := range cases {
		start := time.Now()
		_, ps := Parse([]byte(doc))
		if d := time.Since(start); d > 2*time.Second || len(ps) == 0 {
			t.Errorf("%s: %v, %d problems", name, d, len(ps))
		}
	}
}
