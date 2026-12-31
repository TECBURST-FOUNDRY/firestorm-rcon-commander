// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"

	"golang.org/x/crypto/bcrypt"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/audit"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/auth"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/bans"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/fleet"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/history"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/instance"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/privacy"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/updates"
)

// freshInstall is a new data directory in setup mode: no user, a setup code on disk.
func freshInstall(t *testing.T) (*testEnv, string) {
	dir := t.TempDir()
	st, err := storetest.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	au, _, err := auth.NewWithOptions(st, dir, auth.Options{Setup: true, Cost: bcrypt.MinCost})
	if err != nil {
		t.Fatal(err)
	}
	au.Cost = bcrypt.MinCost
	bs, _ := bans.New(st)
	hs, _ := history.New(st)
	t.Cleanup(hs.Close)
	fl := fleet.New(st, testBox(t, dir), instance.Deps{Bans: bs, History: hs, NoJitter: true})
	fl.Load(t.Context())
	t.Cleanup(fl.Shutdown)
	rb, _ := rbac.New(st)
	srv := newServer(Deps{Auth: au, Fleet: fl, Bans: bs, History: hs, Updates: updates.New("http://127.0.0.1:1", fl), Version: "test",
		RBAC: rb, Audit: audit.New(st), Keys: privacy.NewKeyerFromSecret("t"), SourceURL: "https://example.org/src"})
	ts := httptest.NewServer(srv.securityHeaders(srv))
	t.Cleanup(ts.Close)
	e := &testEnv{t: t, ts: ts, au: au, rbac: rb, audit: audit.New(st), srv: srv, st: st, cl: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	b, err := os.ReadFile(au.SetupPath())
	if err != nil {
		t.Fatal(err)
	}
	return e, strings.TrimSpace(string(b))
}

func TestFirstRunSetup(t *testing.T) {
	t.Parallel()
	e, code := freshInstall(t)
	e.expect(e.do("GET", "/api/setup", nil, nil, ""), 200, "")
	// nothing else works before a user exists
	e.expect(e.do("POST", "/api/auth/login", m{"username": "admin", "password": "whatever-password"}, nil, ""), 401, "invalid_credentials")
	e.expect(e.do("POST", "/api/setup", m{"code": "AAAAA-AAAAA-AAAAA-AAAAA", "username": "boss", "password": "a-long-enough-pass"}, nil, ""), 403, "invalid_setup_code")
	e.expect(e.do("POST", "/api/setup", m{"code": code, "username": "boss", "password": "short"}, nil, ""), 400, "bad_request")
	e.expect(e.do("POST", "/api/setup", m{"code": code, "username": "has space", "password": "a-long-enough-pass"}, nil, ""), 400, "bad_request")
	r := e.do("POST", "/api/setup", m{"code": code, "username": "boss", "displayName": "The Boss", "password": "a-long-enough-pass"}, nil, "")
	e.expect(r, 204, "")
	var cookie string
	for _, c := range r.H.Values("Set-Cookie") {
		if strings.HasPrefix(c, CookieName+"=") {
			cookie = strings.TrimPrefix(strings.SplitN(c, ";", 2)[0], CookieName+"=")
		}
	}
	me := jm(t, e.expect(e.do("GET", "/api/auth/me", nil, nil, cookie), 200, ""))
	if me["user"] != "boss" || len(me["globalPermissions"].([]any)) != 9 || me["initialPassword"] != false {
		t.Fatalf("the new Super admin: %v", me)
	}
	e.expect(e.do("GET", "/api/users", nil, nil, cookie), 200, "")
	// the routes are gone once a user exists, with the right code too
	e.expect(e.do("GET", "/api/setup", nil, nil, ""), 404, "not_found")
	e.expect(e.do("POST", "/api/setup", m{"code": code, "username": "evil", "password": "a-long-enough-pass"}, nil, ""), 404, "not_found")
	if _, err := os.Stat(e.srv.d.Auth.SetupPath()); !os.IsNotExist(err) {
		t.Fatal("the setup code file is still there")
	}
	if rows := e.auditRows(audit.SetupComplete); len(rows) != 1 || rows[0].Actor != "boss" || strings.Contains(rows[0].Detail+rows[0].Target, code) {
		t.Fatalf("audit: %+v", rows)
	}
}

func TestSetupCodeGuessingIsThrottled(t *testing.T) {
	t.Parallel()
	e, code := freshInstall(t)
	hit := false
	for i := 0; i < 15; i++ {
		r := e.do("POST", "/api/setup", m{"code": "WRONG", "username": "boss", "password": "a-long-enough-pass"}, nil, "")
		if r.Code == 429 {
			hit = true
		}
	}
	if !hit {
		t.Fatal("no limit on wrong setup codes")
	}
	// even the right code is refused from a client over its limit
	if r := e.do("POST", "/api/setup", m{"code": code, "username": "boss", "password": "a-long-enough-pass"}, nil, ""); r.Code != 429 {
		t.Fatalf("right code after the flood: %d", r.Code)
	}
}

func TestExistingInstallNeverShowsSetup(t *testing.T) {
	t.Parallel()
	e := setup(t)
	e.expect(e.do("GET", "/api/setup", nil, nil, ""), 404, "not_found")
	e.expect(e.do("POST", "/api/setup", m{"code": "x", "username": "evil", "password": "a-long-enough-pass"}, nil, ""), 404, "not_found")
}

func TestHealthCarriesTheSourceURL(t *testing.T) {
	t.Parallel()
	e, _ := freshInstall(t)
	if o := jm(t, e.expect(e.do("GET", "/api/health", nil, nil, ""), 200, "")); o["sourceUrl"] != "https://example.org/src" {
		t.Fatalf("health: %v", o)
	}
}
