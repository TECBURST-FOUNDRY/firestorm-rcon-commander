// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/audit"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
)

// Regression tests for review 3 of PR #30 (the reviewer's proofs of concept, with assertions), at the HTTP level.

// browser is one browser: it keeps the device cookies the panel sets (any cookie named panel_device*) and sends them
// back, as a browser does for /api/auth/.
type browser struct {
	e       *testEnv
	cookies map[string]string
	n       int // distinct client addresses behind the proxy
}

func (e *testEnv) newBrowser() *browser { return &browser{e: e, cookies: map[string]string{}} }

func (b *browser) header(xff string) map[string]string {
	var parts []string
	for k, v := range b.cookies {
		parts = append(parts, k+"="+v)
	}
	return map[string]string{"Cookie": strings.Join(parts, "; "), "X-Forwarded-For": xff}
}

func (b *browser) keep(r resp) {
	for _, c := range r.H.Values("Set-Cookie") {
		kv := strings.SplitN(strings.SplitN(c, ";", 2)[0], "=", 2)
		if strings.HasPrefix(kv[0], DeviceCookieName) {
			if strings.Contains(c, "Max-Age=0") || strings.Contains(c, "Max-Age=-1") {
				delete(b.cookies, kv[0])
			} else {
				b.cookies[kv[0]] = kv[1]
			}
		}
	}
}

func (b *browser) login(name, pw, xff string) resp {
	r := b.e.do("POST", "/api/auth/login", map[string]string{"username": name, "password": pw}, b.header(xff), "")
	b.keep(r)
	return r
}

func sessionOf(r resp) string {
	for _, c := range r.H.Values("Set-Cookie") {
		if strings.HasPrefix(c, CookieName+"=") {
			return strings.TrimPrefix(strings.SplitN(c, ";", 2)[0], CookieName+"=")
		}
	}
	return ""
}

func (b *browser) changePassword(session, current, next, xff string) resp {
	r := b.e.do("POST", "/api/auth/password", map[string]string{"current": current, "next": next}, b.header(xff), session)
	b.keep(r)
	return r
}

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fakeClock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func proxied(d *Deps) { d.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")} }

// strangerHoldsTheGate keeps the username gate of name closed for the given time: every second one poll (refused ones
// are free) and one real guess whenever the gate opens, each from a new address. It returns the guesses spent.
func strangerHoldsTheGate(e *testEnv, c *fakeClock, name string, d time.Duration) int {
	guesses := 0
	for t := time.Duration(0); t < d; t += 5 * time.Second {
		if r := e.loginBody(name, "wrong", map[string]string{"X-Forwarded-For": "203.0.113." + strconv.Itoa(guesses/4%250+1)}); r.Code == 401 {
			guesses++
		}
		c.add(5 * time.Second)
	}
	return guesses
}

// N2: the first password change (the UI forces it) must not drop the owner's device trust.
func TestPoC3PasswordChangeDropsDeviceTrust(t *testing.T) {
	t.Parallel()
	e := setup(t, proxied)
	c := &fakeClock{t: time.Now()}
	e.au.Now = c.now
	b := e.newBrowser()
	r := b.login("admin", e.pw, "10.0.0.1")
	if r.Code != 204 || len(b.cookies) == 0 {
		t.Fatalf("login: %d, device cookies %v", r.Code, b.cookies)
	}
	next := "the-new-long-password"
	if r := b.changePassword(sessionOf(r), e.pw, next, "10.0.0.1"); r.Code != 204 {
		t.Fatalf("password change: %d %s", r.Code, r.Body)
	}
	if g := strangerHoldsTheGate(e, c, "admin", time.Minute); g == 0 {
		t.Fatal("the stranger never got a guess in: the test does not hold the gate")
	}
	if r := b.login("admin", next, "10.0.0.1"); r.Code != 204 {
		t.Fatalf("the owner's own browser, with its device cookie and the new password: %d, want 204", r.Code)
	}
}

// N2: another login in the same browser must not replace the admin's device cookie, and a stranger holding the
// admin gate for a long time never keeps the owner's browser out.
func TestPoC3GateHeldClosed(t *testing.T) {
	t.Parallel()
	e := setup(t, proxied)
	c := &fakeClock{t: time.Now()}
	e.au.Now = c.now
	e.newUser("mod", "moderator", tagScope("eu"))
	b := e.newBrowser()
	if r := b.login("admin", e.pw, "10.0.0.1"); r.Code != 204 {
		t.Fatalf("admin: %d", r.Code)
	}
	if r := b.login("mod", "a-long-enough-pass", "10.0.0.1"); r.Code != 204 {
		t.Fatalf("mod: %d", r.Code)
	}
	if len(b.cookies) != 2 {
		t.Fatalf("one device cookie per account, got %v", b.cookies)
	}
	if g := strangerHoldsTheGate(e, c, "admin", 20*time.Minute); g < 5 {
		t.Fatalf("the stranger got only %d guesses in", g)
	}
	for i := 0; i < 3; i++ {
		if r := b.login("admin", e.pw, "10.0.0.1"); r.Code != 204 {
			t.Fatalf("the owner's trusted browser, try %d: %d, want 204", i, r.Code)
		}
	}
}

// N2: the pre-upgrade cookie name keeps working, and is replaced by the per-account one at the next login.
func TestN2LegacyDeviceCookieStillWorks(t *testing.T) {
	t.Parallel()
	e := setup(t, proxied)
	c := &fakeClock{t: time.Now()}
	e.au.Now = c.now
	b := e.newBrowser()
	b.login("admin", e.pw, "10.0.0.1")
	legacy := &browser{e: e, cookies: map[string]string{}}
	for k, v := range b.cookies {
		if k != DeviceCookieName {
			legacy.cookies[DeviceCookieName] = v
		}
	}
	strangerHoldsTheGate(e, c, "admin", 2*time.Minute)
	r := legacy.login("admin", e.pw, "10.0.0.1")
	if r.Code != 204 {
		t.Fatalf("legacy cookie: %d", r.Code)
	}
	if _, ok := legacy.cookies[DeviceCookieName]; ok || len(legacy.cookies) != 1 {
		t.Fatalf("the legacy cookie is replaced: %v", legacy.cookies)
	}
}

// m-g: audit rows are append-only: the first failure of a window is a row, later ones change nothing, the lock row
// carries the count.
func TestMgFailedLoginRowsAreNeverEdited(t *testing.T) {
	t.Parallel()
	e := setup(t)
	e.loginBody("admin", "wrong", nil)
	first, _ := e.audit.List(audit.Filter{Action: audit.LoginFailed, Limit: 100})
	if len(first) != 1 {
		t.Fatalf("first failure: %d rows", len(first))
	}
	was := first[0]
	for i := 0; i < 11; i++ {
		e.loginBody("admin", "wrong", nil)
	}
	now, _ := e.audit.List(audit.Filter{Action: audit.LoginFailed, Limit: 100})
	if len(now) != 1 || now[0] != was {
		t.Fatalf("a failed-login row was edited: %+v -> %+v", was, now)
	}
	locks, _ := e.audit.List(audit.Filter{Action: audit.LoginLocked, Limit: 100})
	if len(locks) != 1 || !strings.Contains(locks[0].Detail, "5 failures") {
		t.Fatalf("the lock rows carry the count: %+v", locks)
	}
}

// m-c: an alias session with the HWID and UUID of the main session (another IP) is the same person: no second ban.
func TestMcAliasSessionWithTheSameValuesIsNoDuplicateBan(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	anna := w.sessionID(w.admin, w.eu1)
	dup := w.addSession(t, w.eu1, "5", "Anna", "10.1.1.1", secretHWID, secretUUID)
	before := len(w.rawBans(w.admin, "?active=all"))
	r := w.do("POST", "/api/bans", map[string]any{"sessionId": anna, "aliasSessions": []int64{dup, dup}, "identifiers": []string{"hwid", "uuid", "ip"},
		"reason": "x", "reach": "server", "serverId": w.eu1}, nil, w.admin)
	if r.Code != 201 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	if n := len(w.rawBans(w.admin, "?active=all")) - before; n != 1 {
		t.Fatalf("one ban for one HWID/UUID set, got %d", n)
	}
}

// An alias session with the HWID and UUID of the main session is left out only for a caller who may read the identifiers
// of both servers; for any other the alias ban is made, so its absence tells nothing about a hidden player (issue #91).
func TestAliasSessionOfAHiddenPlayerIsBannedWhenIdentifiersAreNotReadable(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	blind := w.newUser("blind", rbac.RoleModerator, rbac.AllScope)
	anna := w.sessionID(w.admin, w.eu1)
	same := w.addSession(t, w.us1, "5", "Hidden", "10.1.1.1", secretHWID, secretUUID)
	ban := func(c string) int {
		before := len(w.rawBans(w.admin, "?active=all"))
		r := w.do("POST", "/api/bans", map[string]any{"sessionId": anna, "aliasSessions": []int64{same, same}, "identifiers": []string{"hwid", "uuid"},
			"reason": "x", "reach": "all"}, nil, c)
		if r.Code != 201 {
			t.Fatalf("%d %s", r.Code, r.Body)
		}
		return len(w.rawBans(w.admin, "?active=all")) - before
	}
	if n := ban(blind); n != 2 {
		t.Fatalf("a caller who cannot read the identifiers must get the alias ban too: %d bans", n)
	}
	if n := ban(w.admin); n != 1 {
		t.Fatalf("a caller who reads both servers' identifiers gets one ban: %d", n)
	}
}

// Refused writes and opened server pages are audited once per account, server and surface in ten minutes (issue #91); a
// refused write on another surface has its own row, and the rows come back after the ten minutes.
func TestRepeatedRefusalsAndOpenedPagesAreAuditedOncePerTenMinutes(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	clock := time.Now()
	w.srv.now = func() time.Time { return clock }
	refused := func(method, path string) {
		t.Helper()
		if r := w.do(method, path, map[string]any{"name": "x"}, nil, w.mod); r.Code != 403 {
			t.Fatalf("%s %s: %d %s", method, path, r.Code, r.Body)
		}
	}
	for i := 0; i < 5; i++ {
		refused("POST", "/api/servers")
	}
	if n := len(w.auditRowsBy(audit.AccessDenied, "mod")); n != 1 {
		t.Fatalf("five refused writes on one surface: %d rows", n)
	}
	refused("PATCH", "/api/servers/"+w.eu1)
	if n := len(w.auditRowsBy(audit.AccessDenied, "mod")); n != 2 {
		t.Fatalf("a refused write on another surface has its own row: %d rows", n)
	}
	history := func() (n int) {
		for _, e := range w.auditRowsBy(audit.IdentifiersOpen, "") {
			if e.Target == "history" {
				n++
			}
		}
		return n
	}
	for i := 0; i < 5; i++ {
		w.do("GET", "/api/servers/"+w.eu1+"/history", nil, nil, w.admin)
	}
	if n := history(); n != 1 {
		t.Fatalf("five opened pages: %d rows", n)
	}
	clock = clock.Add(11 * time.Minute)
	refused("POST", "/api/servers")
	w.do("GET", "/api/servers/"+w.eu1+"/history", nil, nil, w.admin)
	if n := len(w.auditRowsBy(audit.AccessDenied, "mod")); n != 3 {
		t.Fatalf("after ten minutes the refusal is written again: %d rows", n)
	}
	if n := history(); n != 2 {
		t.Fatalf("after ten minutes the page is written again: %d rows", n)
	}
}
