// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"bytes"
	"encoding/base32"
	"encoding/json"
	"log"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/audit"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/mfa"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
)

func (e *testEnv) auditCount(action string) int {
	return len(one(e.audit.List(audit.Filter{Action: action, Limit: 100})))
}

func setCookie(r resp, name string) string {
	for _, c := range r.H.Values("Set-Cookie") {
		if strings.HasPrefix(c, name+"=") {
			return strings.TrimPrefix(strings.SplitN(c, ";", 2)[0], name+"=")
		}
	}
	return ""
}

func jsonOf(b []byte) map[string]any {
	var m map[string]any
	json.Unmarshal(b, &m)
	return m
}

func (e *testEnv) loginRaw(name, pw string, hdr map[string]string) resp {
	return e.do("POST", "/api/auth/login", map[string]string{"username": name, "password": pw}, hdr, "")
}

func ticketHdr(t string) map[string]string {
	return map[string]string{"Cookie": TicketCookieName + "=" + t}
}

// enrolTOTP enrols a TOTP for the session and returns the secret and the recovery codes.
func (e *testEnv) enrolTOTP(cookie string) (secret []byte, codes []string, newCookie string) {
	e.t.Helper()
	e.reauthIfNeeded(cookie)
	r := e.do("POST", "/api/account/totp", map[string]any{}, nil, cookie)
	if r.Code != 200 {
		e.t.Fatalf("totp begin: %d %s", r.Code, r.Body)
	}
	b := jsonOf(r.Body)
	if !strings.HasPrefix(b["qr"].(string), "data:image/png;base64,") || !strings.HasPrefix(b["uri"].(string), "otpauth://totp/") {
		e.t.Fatalf("enrolment answer: %s", r.Body)
	}
	secret, _ = base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(b["secret"].(string))
	r = e.do("POST", "/api/account/totp/confirm", map[string]string{"code": "000000"}, nil, cookie)
	if r.Code != 401 {
		e.t.Fatalf("a wrong code confirmed: %d %s", r.Code, r.Body)
	}
	r = e.do("POST", "/api/account/totp/confirm", map[string]string{"code": mfa.Code(secret, time.Now())}, nil, cookie)
	if r.Code != 200 {
		e.t.Fatalf("totp confirm: %d %s", r.Code, r.Body)
	}
	var out struct{ RecoveryCodes []string }
	json.Unmarshal(r.Body, &out)
	return secret, out.RecoveryCodes, setCookie(r, CookieName)
}

// reauthIfNeeded makes a full session without a second factor explicitly fresh by the password of the test users (an
// enrolment-only session needs none: it was just authenticated by its password).
func (e *testEnv) reauthIfNeeded(cookie string) {
	e.t.Helper()
	if jsonOf(e.do("GET", "/api/auth/me", nil, nil, cookie).Body)["stage"] == "enrol" {
		return
	}
	for _, pw := range []string{"a-long-enough-pass", e.pw} {
		if e.do("POST", "/api/account/reauth", map[string]string{"method": "password", "value": pw}, nil, cookie).Code == 204 {
			return
		}
	}
}

func nextStepCode(secret []byte) string {
	return mfa.Code(secret, time.Now().Add(mfa.Period*time.Second))
}

func TestTwoFactorLoginFlow(t *testing.T) {
	var logs bytes.Buffer
	log.SetOutput(&logs)
	defer log.SetOutput(os.Stderr)
	e := setup(t)
	ann := e.newUser("ann", rbac.RoleViewer, rbac.AllScope)
	secret, codes, _ := e.enrolTOTP(ann)
	if len(codes) != 10 {
		t.Fatalf("recovery codes: %v", codes)
	}
	// a second enrolment of an active TOTP is refused
	if r := e.do("POST", "/api/account/totp", map[string]any{}, nil, ann); r.Code != 409 || errCode(r.Body) != "totp_active" {
		t.Errorf("%d %s", r.Code, r.Body)
	}
	// enrolling ended the other sessions
	if r := e.do("GET", "/api/auth/me", nil, nil, ann); r.Code != 200 {
		t.Fatalf("the enrolling session itself must stay: %d", r.Code)
	}

	// the password alone: a ticket, no session, no device cookie
	r := e.loginRaw("ann", "a-long-enough-pass", nil)
	if r.Code != 200 || setCookie(r, CookieName) != "" || strings.Contains(strings.Join(r.H.Values("Set-Cookie"), ";"), DeviceCookieName) {
		t.Fatalf("password step: %d %s %v", r.Code, r.Body, r.H.Values("Set-Cookie"))
	}
	tk := setCookie(r, TicketCookieName)
	if tk == "" || !strings.Contains(string(r.Body), `"totp"`) {
		t.Fatalf("no ticket: %s", r.Body)
	}
	if r := e.do("GET", "/api/auth/me", nil, ticketHdr(tk), ""); r.Code != 401 {
		t.Errorf("the ticket is a session: %d", r.Code)
	}
	if r := e.do("POST", "/api/auth/2fa", map[string]string{"method": "totp", "code": "123456"}, nil, ""); r.Code != 401 || errCode(r.Body) != "two_factor_expired" {
		t.Errorf("no ticket: %d %s", r.Code, r.Body)
	}
	if r := e.do("POST", "/api/auth/2fa", map[string]string{"method": "totp", "code": "000000"}, ticketHdr(tk), ""); r.Code != 401 || errCode(r.Body) != "invalid_code" {
		t.Errorf("wrong code: %d %s", r.Code, r.Body)
	}
	code := nextStepCode(secret)
	r = e.do("POST", "/api/auth/2fa", map[string]string{"method": "totp", "code": code}, ticketHdr(tk), "")
	sess := setCookie(r, CookieName)
	if r.Code != 204 || sess == "" || setCookie(r, "panel_device_"+strings.TrimPrefix(deviceCookieName("ann"), DeviceCookieName+"_")) == "" {
		t.Fatalf("second step: %d %s %v", r.Code, r.Body, r.H.Values("Set-Cookie"))
	}
	if r := e.do("GET", "/api/auth/me", nil, nil, sess); r.Code != 200 {
		t.Errorf("session after the second step: %d", r.Code)
	}
	// the ticket is spent; the same code on a new login is a replay
	if r := e.do("POST", "/api/auth/2fa", map[string]string{"method": "totp", "code": code}, ticketHdr(tk), ""); r.Code != 401 {
		t.Errorf("a spent ticket: %d", r.Code)
	}
	tk2 := setCookie(e.loginRaw("ann", "a-long-enough-pass", nil), TicketCookieName)
	if r := e.do("POST", "/api/auth/2fa", map[string]string{"method": "totp", "code": code}, ticketHdr(tk2), ""); r.Code != 401 || errCode(r.Body) != "invalid_code" {
		t.Errorf("a TOTP code worked twice: %d %s", r.Code, r.Body)
	}
	// a recovery code works once and says how many are left
	r = e.do("POST", "/api/auth/2fa", map[string]string{"method": "recovery", "code": strings.ToUpper(codes[0])}, ticketHdr(tk2), "")
	if r.Code != 200 || jsonOf(r.Body)["recoveryLeft"].(float64) != 9 || setCookie(r, CookieName) == "" {
		t.Fatalf("recovery login: %d %s", r.Code, r.Body)
	}
	tk3 := setCookie(e.loginRaw("ann", "a-long-enough-pass", nil), TicketCookieName)
	if r := e.do("POST", "/api/auth/2fa", map[string]string{"method": "recovery", "code": codes[0]}, ticketHdr(tk3), ""); r.Code != 401 {
		t.Errorf("a recovery code worked twice: %d", r.Code)
	}
	// regenerating needs a fresh check and invalidates the old set
	if r := e.do("POST", "/api/account/recovery-codes", map[string]any{}, nil, sess); r.Code != 428 {
		t.Fatalf("regenerate right after login needs an explicit reauth: %d %s", r.Code, r.Body)
	}
	e.expect(e.do("POST", "/api/account/reauth", map[string]string{"method": "recovery", "value": codes[2]}, nil, sess), 204, "")
	if r := e.do("POST", "/api/account/recovery-codes", map[string]any{}, nil, sess); r.Code != 200 {
		t.Fatalf("regenerate after a reauth: %d %s", r.Code, r.Body)
	}
	if e.auditCount("twofactor.recovery_used") == 0 {
		t.Error("a recovery login left no audit row")
	}
	// nothing the user typed or was shown is in the log
	for _, secretText := range append(codes, code, base32.StdEncoding.EncodeToString(secret)) {
		if strings.Contains(logs.String(), secretText) {
			t.Errorf("%q is in the log", secretText)
		}
	}
	var enc string
	e.st.DB.QueryRow(`SELECT secret_enc FROM totp`).Scan(&enc)
	if enc == "" || strings.Contains(enc, base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(secret)) || strings.Contains(enc, string(secret)) {
		t.Error("the TOTP secret is not encrypted at rest")
	}
	var plain int
	e.st.DB.QueryRow(`SELECT COUNT(*) FROM recovery_codes WHERE code_hash=?`, codes[1]).Scan(&plain)
	if plain != 0 {
		t.Error("a recovery code is stored in plain")
	}
}

func TestSecondStepIsThrottledAndDeviceCookieDoesNotSkipIt(t *testing.T) {
	t.Parallel()
	e := setup(t)
	ann := e.newUser("ann", rbac.RoleViewer, rbac.AllScope)
	// the first login (before any factor) gave this browser its device cookie
	r := e.loginRaw("ann", "a-long-enough-pass", nil)
	device := setCookie(r, deviceCookieName("ann"))
	if device == "" {
		t.Fatal("no device cookie")
	}
	secret, _, _ := e.enrolTOTP(ann)
	hdr := map[string]string{"Cookie": deviceCookieName("ann") + "=" + device}
	r = e.loginRaw("ann", "a-long-enough-pass", hdr)
	if r.Code != 200 || setCookie(r, CookieName) != "" {
		t.Fatalf("a trusted browser skipped the second factor: %d %s", r.Code, r.Body)
	}
	tk := setCookie(r, TicketCookieName)
	for i := 0; i < 5; i++ {
		// (the wrong code of the enrolment counted as the first failure of this pair)
		if r := e.do("POST", "/api/auth/2fa", map[string]string{"method": "totp", "code": "000000"}, ticketHdr(tk), ""); r.Code != 401 && !(i == 4 && r.Code == 429) {
			t.Fatalf("attempt %d: %d %s", i, r.Code, r.Body)
		}
	}
	// five failures: the ticket is gone, and the pair is locked even for a fresh ticket
	r = e.loginRaw("ann", "a-long-enough-pass", hdr)
	tk2 := setCookie(r, TicketCookieName)
	if r := e.do("POST", "/api/auth/2fa", map[string]string{"method": "totp", "code": nextStepCode(secret)}, ticketHdr(tk2), ""); r.Code != 429 {
		t.Errorf("a locked pair accepted the right code: %d %s", r.Code, r.Body)
	}
	if e.auditCount("login.locked") == 0 {
		t.Error("the lock left no audit row")
	}
}

func TestRequiredTwoFactorGivesAnEnrolmentOnlySession(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	role := w.mustRole("Staff", rbac.ServersView)
	if r := w.do("PATCH", "/api/roles/"+role, map[string]any{"requireTwoFactor": true}, nil, w.admin); r.Code != 200 || !strings.Contains(string(r.Body), `"requireTwoFactor":true`) {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	if _, err := w.au.CreateUser("bob", "", "a-long-enough-pass"); err != nil {
		t.Fatal(err)
	}
	bob := w.userID("bob")
	w.rbac.AddBinding(role, rbac.UserSubject(bob), rbac.AllScope)
	enrol := w.loginAs("bob", "a-long-enough-pass")
	me := jsonOf(w.do("GET", "/api/auth/me", nil, nil, enrol).Body)
	if me["stage"] != "enrol" || me["twoFactorRequired"] != true || len(me["servers"].(map[string]any)) != 0 {
		t.Fatalf("me in the enrolment session: %v", me)
	}
	// every declared route except the enrolment ones refuses the session; the ones it may use do not
	openRoutes := map[string]bool{"GET /api/auth/me": true, "POST /api/auth/logout": true, "GET /api/account/security": true, "POST /api/account/reauth": true,
		"POST /api/account/reauth/passkey/begin": true, "POST /api/account/reauth/passkey/finish": true, "POST /api/account/totp": true, "POST /api/account/totp/confirm": true,
		"POST /api/account/passkeys/begin": true, "POST /api/account/passkeys/finish": true}
	n := 0
	for _, d := range w.srv.Routes() {
		if d.Public {
			continue
		}
		method, p, _ := strings.Cut(d.Pattern, " ")
		p = strings.NewReplacer("{id}", w.eu1, "{playerId}", "5", "{cmd}", "help", "{provider}", "x").Replace(p)
		if method == "POST" && p == "/api/auth/logout" {
			continue
		}
		var body any
		if method != "GET" {
			body = map[string]any{}
		}
		r := w.do(method, p, body, nil, enrol)
		open := openRoutes[d.Pattern]
		if n++; !open && (r.Code != 403 || errCode(r.Body) != "two_factor_required") {
			t.Errorf("%s: an enrolment-only session got %d %s", d.Pattern, r.Code, r.Body)
		}
		if open && errCode(r.Body) == "two_factor_required" {
			t.Errorf("%s is refused to the enrolment session", d.Pattern)
		}
	}
	if n < 40 {
		t.Fatalf("only %d routes swept", n)
	}
	if c, _ := w.sse("/api/events", enrol, time.Second); c != 403 {
		t.Errorf("a stream for an enrolment-only session: %d", c)
	}
	// enrolling opens a full session with a new id and ends the old one
	secret, codes, full := w.enrolTOTP(enrol)
	if full == "" || full == enrol || len(codes) != 10 {
		t.Fatalf("no new session after enrolling: %q", full)
	}
	if r := w.do("GET", "/api/auth/me", nil, nil, enrol); r.Code != 401 {
		t.Errorf("the enrolment session survived: %d", r.Code)
	}
	if me := jsonOf(w.do("GET", "/api/auth/me", nil, nil, full).Body); me["stage"] != "full" || len(me["servers"].(map[string]any)) == 0 {
		t.Errorf("me after enrolling: %v", me)
	}
	// the last factor cannot go while the role requires one
	if r := w.do("DELETE", "/api/account/totp", nil, nil, full); r.Code != 409 || errCode(r.Body) != "two_factor_required" {
		t.Errorf("removing the last factor: %d %s", r.Code, r.Body)
	}
	_ = secret
	// the break-glass admin and provider accounts are exempt: no enrolment session for the admin even when its role requires it
	w.do("PATCH", "/api/roles/super_admin", map[string]any{"requireTwoFactor": true}, nil, w.admin)
	adminAgain := w.loginAs("admin", w.pw)
	if me := jsonOf(w.do("GET", "/api/auth/me", nil, nil, adminAgain).Body); me["stage"] != "full" || me["breakGlass"] != true {
		t.Errorf("the break-glass admin: %v", me)
	}
	pu, _, _ := w.au.ProviderUser("idp", "sub-1", "P")
	w.rbac.AddBinding(role, rbac.UserSubject(pu.ID), rbac.AllScope)
	if w.srv.twoFactorRequired(pu.ID) {
		t.Error("a provider account is held to the role's requirement")
	}
}

func TestRequireTwoFactorOffNeedsTheCeiling(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	role := w.mustRole("Staff", rbac.ServersView)
	w.do("PATCH", "/api/roles/"+role, map[string]any{"requireTwoFactor": true}, nil, w.admin)
	w.rbac.AddBinding(role, rbac.UserSubject(w.userID("ida")), rbac.AllScope)
	// users.manage + rbac.manage but not everything the holders have: here the actor lacks the role's permission
	lim := w.custom("limited", "RBAC only", []rbac.Perm{rbac.RBACManage})
	if r := w.do("PATCH", "/api/roles/"+role, map[string]any{"requireTwoFactor": false}, nil, lim); r.Code != 403 {
		t.Errorf("a role editor without the role's permissions lowered its security: %d %s", r.Code, r.Body)
	}
	if r := w.do("PATCH", "/api/roles/"+role, map[string]any{"requireTwoFactor": false}, nil, w.admin); r.Code != 200 {
		t.Errorf("%d %s", r.Code, r.Body)
	}
	if r := w.do("PATCH", "/api/roles/viewer", map[string]any{"requireTwoFactor": true}, nil, w.admin); r.Code != 200 {
		t.Errorf("a built-in role takes the flag: %d %s", r.Code, r.Body)
	}
	if r := w.do("PATCH", "/api/roles/viewer", map[string]any{"name": "x"}, nil, w.admin); r.Code != 400 {
		t.Errorf("a built-in role was renamed: %d", r.Code)
	}
}

func TestAdminResetOfTwoFactor(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	secretV, _, vsess := w.enrolTOTP(w.viewer)
	_ = secretV
	vid := w.userID("viewer")
	mgr := w.custom("mgr", "Accounts", []rbac.Perm{rbac.UsersManage})
	// the manager does not hold what the viewer's bindings grant: the ceiling refuses
	if r := w.do("DELETE", "/api/users/"+vid+"/two-factor", nil, nil, mgr); r.Code != 403 {
		t.Errorf("reset beyond the ceiling: %d %s", r.Code, r.Body)
	}
	// nobody resets their own through this route
	if r := w.do("DELETE", "/api/users/"+w.userID("admin")+"/two-factor", nil, nil, w.admin); r.Code != 403 || !strings.Contains(string(r.Body), "self") {
		t.Errorf("self reset: %d %s", r.Code, r.Body)
	}
	if r := w.do("DELETE", "/api/users/"+vid+"/two-factor", nil, nil, w.admin); r.Code != 204 {
		t.Fatalf("reset: %d %s", r.Code, r.Body)
	}
	if r := w.do("GET", "/api/auth/me", nil, nil, vsess); r.Code != 401 {
		t.Errorf("the account's sessions survived the reset: %d", r.Code)
	}
	if r := w.loginRaw("viewer", "a-long-enough-pass", nil); r.Code != 204 {
		t.Errorf("login after the reset: %d %s", r.Code, r.Body)
	}
	if w.auditCount("twofactor.reset") == 0 {
		t.Error("no audit row")
	}
}

func TestInviteResetDoesNotSkipTheSecondFactor(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.enrolTOTP(w.viewer)
	vid := w.userID("viewer")
	r := w.do("POST", "/api/users/"+vid+"/invite", map[string]any{}, nil, w.admin)
	if r.Code != 200 && r.Code != 201 {
		t.Fatalf("invite: %d %s", r.Code, r.Body)
	}
	var inv struct{ Token, URL string }
	json.Unmarshal(r.Body, &inv)
	tok := inv.Token
	if tok == "" {
		tok = inv.URL[strings.Index(inv.URL, "#")+1:]
	}
	r = w.do("POST", "/api/invite/accept", map[string]string{"token": tok, "password": "another-long-password"}, nil, "")
	if r.Code != 200 || setCookie(r, CookieName) != "" || !strings.Contains(string(r.Body), "loginRequired") {
		t.Errorf("a password reset by invite opened a session around the second factor: %d %s", r.Code, r.Body)
	}
}

func decodeSecret(t *testing.T, s string) []byte {
	t.Helper()
	b, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
