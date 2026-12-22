// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"bytes"
	"log"
	"net/http"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/audit"
)

// Regression tests for the review of PR #30 (I3, I4, M10) at the HTTP level.

func (e *testEnv) loginBody(name, pw string, hdr map[string]string) resp {
	return e.do("POST", "/api/auth/login", map[string]string{"username": name, "password": pw}, hdr, "")
}

// I4: a long username is refused before throttling and audit; it can neither fill the audit log nor the throttle map.
func TestI4LongUsernameIsRefusedBeforeAnythingIsStored(t *testing.T) {
	t.Parallel()
	e := setup(t)
	long := strings.Repeat("A", 60000)
	for i := 0; i < 10; i++ {
		if r := e.loginBody(long, "x", nil); r.Code != 400 {
			t.Fatalf("%d", r.Code)
		}
	}
	if r := e.loginBody(strings.Repeat("A", 65), "x", nil); r.Code != 400 {
		t.Fatalf("65 bytes: %d", r.Code)
	}
	if rows, _ := e.audit.List(audit.Filter{Action: audit.LoginFailed, Limit: 100}); len(rows) != 0 {
		t.Fatalf("audit rows for refused usernames: %d", len(rows))
	}
	if r := e.loginBody(strings.Repeat("A", 64), "x", nil); r.Code != 401 {
		t.Fatalf("64 bytes is a normal failed login: %d", r.Code)
	}
}

// I4 + I-B: the typed name is Target, never Actor; failed logins of one (name, client) are one audit row with a
// count; a lock is audited once, refused attempts not at all.
func TestI4FailedLoginAuditShape(t *testing.T) {
	t.Parallel()
	e := setup(t)
	for i := 0; i < 12; i++ {
		e.loginBody("admin", "wrong", nil)
	}
	failed, _ := e.audit.List(audit.Filter{Action: audit.LoginFailed, Limit: 100})
	if len(failed) != 1 {
		t.Fatalf("one row per (username, client) and window: %d", len(failed))
	}
	if a := failed[0]; a.Actor != "" || a.Target != "admin" {
		t.Errorf("the typed name belongs in Target: %+v", a)
	}
	if locks, _ := e.audit.List(audit.Filter{Action: audit.LoginLocked, Limit: 100}); len(locks) == 0 || locks[0].Target != "admin" || locks[0].Actor != "" {
		t.Fatalf("one audit row when the lock starts: %+v", locks)
	}
}

// I-B scenario 4: one address cannot write unbounded audit rows.
func TestIBAuditRowsAreAggregatedAndBounded(t *testing.T) {
	t.Parallel()
	e := setup(t)
	now := time.Now()
	e.srv.now = func() time.Time { return now }
	for i := 0; i < 4; i++ {
		e.loginBody("alice", "wrong", nil)
	}
	e.loginBody("bob", "wrong", nil)
	rows, _ := e.audit.List(audit.Filter{Action: audit.LoginFailed, Limit: 100})
	if len(rows) != 2 {
		t.Fatalf("one row per name: %d", len(rows))
	}
	now = now.Add(11 * time.Minute)
	e.loginBody("alice", "wrong", nil)
	if rows, _ = e.audit.List(audit.Filter{Action: audit.LoginFailed, Limit: 100}); len(rows) != 3 {
		t.Fatalf("a new window gets a new row: %d", len(rows))
	}
	// one client, many names: the per-client limit caps the rows
	for i := 0; i < 50; i++ {
		e.loginBody("n"+strconv.Itoa(i), "wrong", nil)
	}
	if rows, _ = e.audit.List(audit.Filter{Action: audit.LoginFailed, Limit: 100}); len(rows) > 3+10 {
		t.Fatalf("rows from one client are bounded: %d", len(rows))
	}
}

// I-B scenario 1: 230 x 401 and no 429 from one address.
func TestIBOneClientIsLimitedAcrossUsernames(t *testing.T) {
	t.Parallel()
	e := setup(t)
	codes := map[int]int{}
	for i := 0; i < 40; i++ {
		codes[e.loginBody("user"+strconv.Itoa(i), "x", nil).Code]++
	}
	if codes[401] != 10 || codes[429] != 30 {
		t.Fatalf("10 failures per client and window, then 429: %v", codes)
	}
}

func TestIBUsernameGateAnswers429WithRetryAfter(t *testing.T) {
	t.Parallel()
	e := setup(t, func(d *Deps) { d.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")} })
	e.au.BaseDelay, e.au.MaxDelay = time.Minute, time.Hour
	c := &fakeClock{t: time.Now()} // a frozen clock: a slow runner must neither outlast the gate nor shorten Retry-After
	e.au.Now = c.now
	for i := 0; i < 5; i++ {
		e.loginBody("admin", "wrong", map[string]string{"X-Forwarded-For": "198.51.100." + strconv.Itoa(i+1)})
	}
	start := time.Now()
	r := e.loginBody("admin", e.pw, map[string]string{"X-Forwarded-For": "198.51.100.99"})
	if r.Code != 429 || r.H.Get("Retry-After") != "60" || time.Since(start) > time.Second {
		t.Fatalf("%d retry-after=%q after %v", r.Code, r.H.Get("Retry-After"), time.Since(start))
	}
}

// m2: a loopback peer that sends X-Forwarded-For without -trusted-proxy is a misconfigured reverse proxy.
func TestM2ForwardedForFromLoopbackWithoutTrustedProxyIsWarned(t *testing.T) {
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	e := setup(t)
	now := time.Now()
	e.srv.now = func() time.Time { return now }
	hdr := map[string]string{"X-Forwarded-For": "203.0.113.5"}
	e.do("GET", "/api/health", nil, hdr, "")
	e.do("GET", "/api/health", nil, hdr, "")
	if n := strings.Count(buf.String(), "trusted-proxy"); n != 1 {
		t.Fatalf("one warning, not %d: %q", n, buf.String())
	}
	now = now.Add(61 * time.Minute)
	e.do("GET", "/api/health", nil, hdr, "")
	if n := strings.Count(buf.String(), "trusted-proxy"); n != 2 {
		t.Fatalf("one more after an hour: %d", n)
	}
	buf.Reset()
	e.do("GET", "/api/health", nil, nil, "")
	if buf.Len() != 0 {
		t.Fatalf("no header, no warning: %q", buf.String())
	}
}

// m2: some proxies send the client as ip:port.
func TestM2ForwardedForEntryWithPort(t *testing.T) {
	t.Parallel()
	e := setup(t, func(d *Deps) { d.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")} })
	for x, want := range map[string]string{"198.51.100.4:5678": "198.51.100.4", "[2001:db8::7]:443": "2001:db8::7", "2001:db8::8": "2001:db8::8"} {
		r, _ := http.NewRequest("GET", "/", nil)
		r.RemoteAddr = "127.0.0.1:1234"
		r.Header.Set("X-Forwarded-For", x)
		if got := e.srv.clientIP(r); got != want {
			t.Fatalf("%q -> %q, want %q", x, got, want)
		}
	}
}

// I3: strangers cannot lock the admin out; the device token a login sets keeps the owner's browser in.
func TestI3AdminStillGetsInAndGetsADeviceToken(t *testing.T) {
	t.Parallel()
	e := setup(t, func(d *Deps) { d.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")} })
	r := e.loginBody("admin", e.pw, nil)
	if r.Code != 204 {
		t.Fatalf("admin from its own address: %d", r.Code)
	}
	var dev string
	for _, c := range r.H.Values("Set-Cookie") {
		if strings.HasPrefix(c, DeviceCookieName) {
			dev = c
		}
	}
	if dev == "" || !strings.Contains(dev, "HttpOnly") || !strings.Contains(dev, "SameSite=Strict") {
		t.Fatalf("device cookie: %q", dev)
	}
	for i := 0; i < 8; i++ { // strangers on other addresses
		e.loginBody("admin", "wrong", map[string]string{"X-Forwarded-For": "198.51.100." + strconv.Itoa(i+1)})
	}
	if r := e.loginBody("admin", e.pw, map[string]string{"X-Forwarded-For": "198.51.100.77"}); r.Code != 429 {
		t.Fatalf("a browser without the device token waits behind the username gate: %d", r.Code)
	}
	cookie := strings.SplitN(dev, ";", 2)[0]
	if r := e.loginBody("admin", e.pw, map[string]string{"Cookie": cookie, "X-Forwarded-For": "198.51.100.78"}); r.Code != 204 {
		t.Fatalf("the owner's browser: %d", r.Code)
	}
}

// M10: guessing the current password is limited like a login.
func TestM10PasswordChangeGuessesAreLimited(t *testing.T) {
	t.Parallel()
	e := setup(t)
	c := e.login()
	var last resp
	for i := 0; i < 7; i++ {
		last = e.do("POST", "/api/auth/password", map[string]string{"current": "wrong", "next": "a-new-long-password"}, nil, c)
	}
	if last.Code != 429 || errCode(last.Body) != "too_many_attempts" {
		t.Fatalf("%d %s", last.Code, last.Body)
	}
	if r := e.do("POST", "/api/auth/password", map[string]string{"current": e.pw, "next": "a-new-long-password"}, nil, c); r.Code != 429 {
		t.Fatalf("right password while locked: %d", r.Code)
	}
}
