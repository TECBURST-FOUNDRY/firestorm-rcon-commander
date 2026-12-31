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

	"golang.org/x/crypto/bcrypt"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/audit"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/auth"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/bans"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/fleet"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/history"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/idp"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/instance"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/secretbox"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

func TestMain(m *testing.M) { os.Exit(storetest.Run(m)) }

// env is a small commander without the HTTP layer: the services the engine works on, wired the way api.wire does.
type env struct {
	t     *testing.T
	dir   string
	st    *store.Store
	au    *auth.Service
	rb    *rbac.Service
	ip    *idp.Service
	fl    *fleet.Fleet
	audit *audit.Log
	eng   *Engine
	// tagsChanged counts OnTagsChange calls
	tagsChanged int
}

func newEnv(t *testing.T) *env {
	t.Helper()
	dir := t.TempDir()
	st, err := storetest.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	au, _, err := auth.NewWithOptions(st, dir, auth.Options{Cost: bcrypt.MinCost})
	if err != nil {
		t.Fatal(err)
	}
	au.Cost = bcrypt.MinCost
	rb, err := rbac.New(st)
	if err != nil {
		t.Fatal(err)
	}
	box, err := idp.NewBox(dir)
	if err != nil {
		t.Fatal(err)
	}
	ip, err := idp.New(st, box, "https://commander.example.org")
	if err != nil {
		t.Fatal(err)
	}
	bs, _ := bans.New(st)
	hs, _ := history.New(st)
	t.Cleanup(hs.Close)
	fl := fleet.New(st, testBox(t, dir), instance.Deps{Bans: bs, History: hs, NoJitter: true, PlayerEvery: time.Hour, GameEvery: time.Hour, InfoEvery: time.Hour, ServiceEvery: time.Hour})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); fl.Shutdown() })
	fl.Load(ctx)
	e := &env{t: t, dir: dir, st: st, au: au, rb: rb, ip: ip, fl: fl, audit: audit.New(st)}
	rb.Servers = fl.Refs
	rb.Active = au.CanLogIn
	rb.Groups, rb.Holders = ip.Groups, ip.Holders
	au.ProviderUsable = ip.Usable
	au.IdentityRefused = ip.Refused
	rb.OnChange = func(users []string) { au.RevokeUsers(users...) }
	fl.OnTagsChange = func() {
		e.tagsChanged++
		au.RevokeUsers(rb.TagScopedUsers()...)
	}
	e.eng = &Engine{DB: st, RBAC: rb, IDP: ip, Auth: au, Fleet: fl, Audit: e.audit,
		Getenv: func(k string) string { return map[string]string{"KC_SECRET": "env-secret"}[k] }}
	return e
}

func (e *env) user(name string) auth.User {
	e.t.Helper()
	u, err := e.au.CreateUser(name, "", "a-long-enough-pass")
	if err != nil {
		e.t.Fatal(err)
	}
	return u
}

func (e *env) server(name string, tags ...string) string {
	e.t.Helper()
	s, err := e.fl.Add(fleet.Input{Name: name, Host: "127.0.0.1", RconPort: 1, Password: "pw", Runtime: "none", Tags: tags})
	if err != nil {
		e.t.Fatal(err)
	}
	return s.ID
}

func (e *env) secretFile(content string) string {
	e.t.Helper()
	p := filepath.Join(e.dir, "secret")
	if err := os.WriteFile(p, []byte(content+"\n"), 0o600); err != nil {
		e.t.Fatal(err)
	}
	return p
}

// run parses and applies a file as the host (no actor).
func (e *env) run(src string) (*Result, []Problem) {
	e.t.Helper()
	f, ps := Parse([]byte(src))
	if len(ps) > 0 {
		return nil, ps
	}
	return e.eng.Run(f, e.dir, nil, true)
}

func (e *env) mustRun(src string) *Result {
	e.t.Helper()
	res, ps := e.run(src)
	if len(ps) > 0 {
		e.t.Fatalf("problems: %v", ps)
	}
	return res
}

func (e *env) auditRows() []audit.Entry { return one(e.audit.List(audit.Filter{Limit: 500})) }

func (e *env) auditBy(actor string) []audit.Entry {
	var out []audit.Entry
	for _, r := range e.auditRows() {
		if r.Actor == actor {
			out = append(out, r)
		}
	}
	return out
}

func problemCodes(ps []Problem) string {
	var c []string
	for _, p := range ps {
		c = append(c, p.Code)
	}
	return strings.Join(c, ",")
}

// dropAdminSuperAdmin removes the Super admin binding of the initial admin, so that a test can make another
// account the last Super admin who can log in.
func (e *env) dropAdminSuperAdmin() {
	e.t.Helper()
	u, _ := e.au.UserByName("admin")
	for _, b := range e.rb.BindingsOf(rbac.UserSubject(u.ID)) {
		if err := e.rb.RemoveBinding(b.ID); err != nil {
			e.t.Fatal(err)
		}
	}
}

// testBox seals the RCON passwords with the key file in dir.
func testBox(t testing.TB, dir string) *secretbox.Box {
	t.Helper()
	b, err := fleet.NewBox(dir)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
