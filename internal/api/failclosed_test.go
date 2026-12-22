// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"context"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/bans"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

// A database that does not answer is 503 with the code the UI knows ("internal"); only a refused session is 401, so
// the UI does not log a person out whose session is fine.
func TestSessionLookupFailureIs503NotAnEndedSession(t *testing.T) {
	t.Parallel()
	e := setup(t)
	cookie := e.login()
	if r := e.do("GET", "/api/servers", nil, nil, cookie); r.Code != 200 {
		t.Fatalf("before: %d", r.Code)
	}
	storetest.FailTable(t, e.st, "auth_sessions")
	r := e.do("GET", "/api/servers", nil, nil, cookie)
	if r.Code != 503 || !strings.Contains(string(r.Body), `"internal"`) || strings.Contains(string(r.Body), "unauthorized") {
		t.Fatalf("a failed session lookup: %d %s", r.Code, r.Body)
	}
	storetest.Heal(e.st)
	if r := e.do("GET", "/api/servers", nil, nil, cookie); r.Code != 200 {
		t.Fatalf("the session ended by itself: %d", r.Code)
	}
}

func TestLoginOfAnAccountWithASecondFactorIs503WhenItsLookupFails(t *testing.T) {
	t.Parallel()
	e := setup(t)
	u, _ := e.au.UserByName("admin")
	if _, err := e.au.AddPasskey(u.ID, "key", "cred-1", "{}"); err != nil {
		t.Fatal(err)
	}
	storetest.FailTable(t, e.st, "passkeys", "totp")
	r := e.do("POST", "/api/auth/login", map[string]string{"username": "admin", "password": e.pw}, nil, "")
	if r.Code != 503 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	for _, c := range r.H.Values("Set-Cookie") {
		if strings.HasPrefix(c, CookieName+"=") && !strings.Contains(c, "Max-Age=0") {
			t.Fatalf("a session cookie came out of a failed login: %s", c)
		}
	}
}

func TestSetupPageAnswers503WhenTheUsersCannotBeCounted(t *testing.T) {
	t.Parallel()
	e, code := freshInstall(t)
	if r := e.do("GET", "/api/setup", nil, nil, ""); r.Code != 200 {
		t.Fatalf("a fresh install has its setup open: %d", r.Code)
	}
	storetest.FailTable(t, e.st, "users")
	if r := e.do("GET", "/api/setup", nil, nil, ""); r.Code != 503 {
		t.Fatalf("status: %d %s", r.Code, r.Body)
	}
	r := e.do("POST", "/api/setup", map[string]string{"code": code, "username": "owner", "password": "a-long-enough-pass"}, nil, "")
	if r.Code != 503 {
		t.Fatalf("complete: %d %s", r.Code, r.Body)
	}
	storetest.Heal(e.st)
	var n int
	e.st.DB.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&n)
	if n != 0 {
		t.Fatalf("%d account(s) were made", n)
	}
}

func TestLocalLoginOffUnreadableRefusesThePasswordLogin(t *testing.T) {
	t.Parallel()
	e := setup(t)
	storetest.Fail(t, e.st, func(q string) bool { return q == `SELECT value FROM settings WHERE key=?` })
	r := e.do("POST", "/api/auth/login", map[string]string{"username": "admin", "password": e.pw}, nil, "")
	if r.Code != 503 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
}

// Bans are matched from memory: the database going away does not lift one.
func TestBanStillHoldsWhenTheDatabaseFails(t *testing.T) {
	t.Parallel()
	e := setup(t)
	if _, err := e.bans.Create(bans.Input{Identity: bans.Identity{HWID: "HWID-1"}, Reason: "x"}); err != nil {
		t.Fatal(err)
	}
	storetest.FailAll(t, e.st)
	if e.bans.Match("any", nil, bans.Identity{HWID: "hwid-1"}) == nil {
		t.Fatal("a ban was lifted by a database failure")
	}
}

// Review 2, F8: a database that did not answer in time is 503 "internal", not 504 "rcon_timeout" (the game server
// did not answer): the first is for the person to try again, the second says something about a server.
func TestDatabaseDeadlineIsNotAGameServerTimeout(t *testing.T) {
	for name, err := range map[string]error{
		"statement deadline": fmt.Errorf("%w: %w", store.ErrUnavailable, context.DeadlineExceeded),
		"wrapped further":    fmt.Errorf("bans: create: %w", fmt.Errorf("%w: %w", store.ErrUnavailable, context.DeadlineExceeded)),
	} {
		w := httptest.NewRecorder()
		fail(w, err)
		if w.Code != 503 || !strings.Contains(w.Body.String(), `"internal"`) {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	w := httptest.NewRecorder()
	fail(w, context.DeadlineExceeded) // a game server that took too long stays what it was
	if w.Code != 504 {
		t.Errorf("an RCON deadline: %d", w.Code)
	}
}

// Review 2, F10 (S10): the owner of a token that cannot be looked up refuses the change of a role's two-factor rule
// at the API too (the wiring in api.go passes the error on): else the token is skipped like a service token.
func TestTokenOwnerLookupFailureIs503AtTheAPI(t *testing.T) {
	w := newWorld(t)
	role := w.mustRole("Staff", rbac.ServersView)
	_, secret, err := w.au.CreateToken("t", w.userID("admin"), "admin", 0)
	if err != nil || secret == "" {
		t.Fatal(err)
	}
	tok, _, err := w.au.TokenOf(secret)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.rbac.AddBinding(role, rbac.TokenSubject(tok.ID), rbac.AllScope); err != nil {
		t.Fatal(err)
	}
	storetest.FailNth(t, w.st, 1, func(q string) bool { return strings.Contains(q, "FROM api_tokens WHERE id=?") })
	r := w.do("PATCH", "/api/roles/"+role, map[string]any{"requireTwoFactor": true}, nil, w.admin)
	if r.Code != 503 {
		t.Fatalf("a token owner that cannot be looked up: %d %s", r.Code, r.Body)
	}
	if got, _ := w.rbac.Role(role); got.RequireTwoFactor {
		t.Fatal("the requirement was changed")
	}
}
