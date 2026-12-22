// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package config

import (
	"context"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

// Review 1 of the PostgreSQL PR, B1: one failed read of tags_managed must not make the plan release the tags a
// person set in the UI. The first such read fails, the later ones work.
func TestFailedTagsManagedReadDoesNotWipeUITags(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id := e.server("eu1", "eu")
	storetest.FailNthTable(t, e.st, 1, "tags_managed")
	_, ps := e.run("version: 1\n")
	if len(ps) == 0 || ps[0].Code != "database" {
		t.Fatalf("a failed read of who owns the tags must refuse the file: %v", ps)
	}
	storetest.Heal(e.st)
	in, _ := e.fl.Get(id)
	if got := strings.Join(in.Config().Tags, ","); got != "eu" {
		t.Fatalf("the UI tags were changed: %q", got)
	}
	var tags string
	e.st.DB.QueryRow(`SELECT tags FROM servers WHERE id=?`, id).Scan(&tags)
	if tags != `["eu"]` {
		t.Fatalf("stored tags: %s", tags)
	}
}

// S9: a reload that fails because the database did not answer is tried again by the poll, although the file is the
// same; the file's change then takes effect.
func TestReloadThatHitADatabaseErrorIsRetriedByThePoll(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	path := filepath.Join(e.dir, "commander.yaml")
	t0 := time.Now().Add(-time.Hour)
	writeFile(t, path, strings.Replace(roleFile, "%s", "Good", 1), t0)
	m := e.manager(path)
	if st := m.Reload("start", nil, false); st.Error != nil {
		t.Fatalf("%+v", st.Error)
	}
	writeFile(t, path, strings.Replace(roleFile, "%s", "Better", 1), t0.Add(time.Minute))
	storetest.FailNth(t, e.st, 1, func(q string) bool { return q == `SELECT value FROM settings WHERE key=?` })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.Start(ctx)
	waitFor(t, "the file's role after the failed first try", func() bool { return e.hasRole("Better") && m.Status().Error == nil })
}

// M6: what a failed write says in the API answer holds nothing of the database error (a connect error names host,
// port, database and user).
func TestApplyFailureAnswerDoesNotQuoteTheDatabaseError(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	storetest.FailNth(t, e.st, 1, func(q string) bool { return q == "BEGIN" })
	_, ps := e.run("version: 1\nroles:\n  - name: R\n    permissions: [servers.view]\n")
	if len(ps) == 0 {
		t.Fatal("the failed write was not reported")
	}
	for _, p := range ps {
		if strings.Contains(p.Message, "injected") || strings.Contains(p.Message, "storetest") {
			t.Fatalf("the message quotes the database error: %q", p.Message)
		}
	}
}

// M8: an export never leaves out a binding or tags because a lookup failed: it fails as a whole.
func TestExportFailsWhenALookupFails(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	u := e.user("alice")
	e.server("eu1", "eu")
	if _, err := e.rb.AddBinding(rbac.RoleViewer, rbac.UserSubject(u.ID), rbac.AllScope); err != nil {
		t.Fatal(err)
	}
	if _, err := e.eng.Export(); err != nil {
		t.Fatal(err)
	}
	storetest.FailNth(t, e.st, 1, func(q string) bool { return strings.Contains(q, "FROM users WHERE id=?") })
	if b, err := e.eng.Export(); err == nil {
		t.Fatalf("the export went on without a user: %s", b)
	}
	storetest.FailNthTable(t, e.st, 1, "tags_managed")
	if b, err := e.eng.Export(); err == nil {
		t.Fatalf("the export went on without the tag owner: %s", b)
	}
}
