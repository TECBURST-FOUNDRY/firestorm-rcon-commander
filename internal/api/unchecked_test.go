// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/descope/virtualwebauthn"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/audit"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/config"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/mfa"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

// Steps whose error was not looked at: the answer, or the audit log, said they were done.

// The first second factor ends the other sessions, which know only the password. Each step after it stands alone: one that
// fails is named in the answer, the others are done (the request cannot be repeated, the factor is on).
func TestFirstFactorNamesWhatWasNotDone(t *testing.T) {
	t.Parallel()
	for step, query := range map[string]string{
		"other_sessions": "SELECT token_hash FROM auth_sessions WHERE user_id=? AND token_hash<>?",
		"recovery_codes": "INSERT INTO recovery_codes",
		"full_session":   "INSERT INTO auth_sessions",
		"":               "-", // nothing fails
	} {
		e := setup(t)
		e.newUser("ann", rbac.RoleViewer, rbac.AllScope)
		if err := e.rbac.SetRequireTwoFactor(nil, rbac.RoleViewer, true); err != nil {
			t.Fatal(err)
		}
		other := e.loginAs("ann", "a-long-enough-pass") // knows the password alone
		if e.stage(other) != "enrol" {
			t.Fatal("no enrolment session")
		}
		ann := e.loginAs("ann", "a-long-enough-pass")
		secret := decodeSecret(t, jsonOf(e.expect(e.do("POST", "/api/account/totp", m{}, nil, ann), 200, "").Body)["secret"].(string))
		storetest.Fail(t, e.st, func(q string) bool { return strings.HasPrefix(q, query) })
		r := e.do("POST", "/api/account/totp/confirm", m{"code": mfa.Code(secret, time.Now())}, nil, ann)
		storetest.Heal(e.st)
		var out struct{ RecoveryCodes, NotDone []string }
		if err := json.Unmarshal(r.Body, &out); err != nil || r.Code != 200 {
			t.Fatalf("%s: %d %s", step, r.Code, r.Body)
		}
		if got := strings.Join(out.NotDone, " "); got != step {
			t.Errorf("not done: %q, want %q", got, step)
		}
		if (len(out.RecoveryCodes) == 10) != (step != "recovery_codes") {
			t.Errorf("%s: %d recovery codes", step, len(out.RecoveryCodes))
		}
		if full := e.stage(setCookie(r, CookieName)) == "full"; full != (step != "full_session") {
			t.Errorf("%s: a full session: %v", step, full)
		}
		if lives := e.stage(other) != ""; lives != (step == "other_sessions") {
			t.Errorf("%s: the other session lives: %v", step, lives)
		}
	}
}

// stage is the login stage of a session, "" when it ended.
func (e *testEnv) stage(cookie string) string {
	s, _ := jsonOf(e.do("GET", "/api/auth/me", nil, nil, cookie).Body)["stage"].(string)
	return s
}

// A confirmation by passkey that could not be stored is not reported as done.
func TestPasskeyReauthSaysWhenItWasNotStored(t *testing.T) {
	t.Parallel()
	e := setup(t)
	ann := e.newUser("ann", rbac.RoleViewer, rbac.AllScope)
	p := newPasskeyRig(e, e.userIDByName("ann"))
	r, _ := p.register(ann, "Laptop")
	e.expect(r, 201, "")
	p.cred.Counter = 5
	hdr := map[string]string{"Cookie": CookieName + "=" + ann}
	ans, _ := p.assert("/api/account/reauth/passkey/begin", hdr, p.rp)
	storetest.Fail(t, e.st, func(q string) bool { return strings.HasPrefix(q, "UPDATE auth_sessions SET fresh_at") })
	if r := e.do("POST", "/api/account/reauth/passkey/finish", json.RawMessage(ans), hdr, ""); r.Code < 500 {
		t.Errorf("answered %d although nothing was stored", r.Code)
	}
}

// A new account whose creation failed halfway is taken back. When that fails, too, the audit log does not say it is gone.
func TestAuditDoesNotClaimARollbackThatFailed(t *testing.T) {
	t.Parallel()
	for _, fails := range []bool{false, true} {
		e := setup(t)
		admin := e.login()
		storetest.Fail(t, e.st, func(q string) bool {
			return strings.HasPrefix(q, "INSERT INTO invites") || fails && strings.HasPrefix(q, "DELETE FROM users")
		})
		if r := e.do("POST", "/api/users", m{"username": "half", "displayName": "Half"}, nil, admin); r.Code < 500 {
			t.Fatalf("%d %s", r.Code, r.Body)
		}
		storetest.Heal(e.st)
		_, there, err := e.au.UserByIDErr(e.userIDByName("half"))
		if err != nil || there != fails {
			t.Fatalf("the account is there: %v (%v), want %v", there, err, fails)
		}
		if said := len(e.auditRows(audit.UserDelete)) == 1; said == there {
			t.Errorf("account there: %v, the audit log says deleted: %v", there, said)
		}
	}
}

// A roles list that could not be read again after the access was removed does not keep the account: its name is free.
func TestRollbackDeletesTheAccountWhenTheAccessCannotBeReadAgain(t *testing.T) {
	t.Parallel()
	e := setup(t)
	admin := e.login()
	var rollback atomic.Bool
	storetest.Fail(t, e.st, func(q string) bool {
		if strings.HasPrefix(q, "INSERT INTO invites") {
			rollback.Store(true)
			return true
		}
		return rollback.Load() && strings.HasPrefix(q, "SELECT id,role_id,subject")
	})
	half := m{"username": "half", "displayName": "Half"}
	if r := e.do("POST", "/api/users", half, nil, admin); r.Code < 500 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	storetest.Heal(e.st)
	if n := len(e.auditRows(audit.UserDelete)); n != 1 {
		t.Errorf("%d audit rows say that the account is gone, want 1", n)
	}
	e.expect(e.do("POST", "/api/users", half, nil, admin), 201, "")
}

// A broken list of what the config file owns: the answer names the value, not the file (no change of it helps).
func TestBrokenOwnersAreNamedInTheAnswer(t *testing.T) {
	t.Parallel()
	e := setup(t)
	admin := e.login()
	if err := e.st.SetSetting(config.SettingOwners, "[broken"); err != nil {
		t.Fatal(err)
	}
	r := e.expect(e.do("PUT", "/api/config/retention", m{"days": 30}, nil, admin), 409, "config_state_broken")
	if !strings.Contains(string(r.Body), config.SettingOwners) {
		t.Errorf("%s", r.Body)
	}
	for _, path := range []string{"/api/config", "/api/providers"} {
		if got := jsonOf(e.expect(e.do("GET", path, nil, nil, admin), 200, "").Body)["brokenState"]; got != config.SettingOwners {
			t.Errorf("%s: brokenState %v", path, got)
		}
	}
	e.expect(e.do("PUT", "/api/auth/local-login", m{"enabled": false}, nil, admin), 409, "config_state_broken")
}

// Logout removes the cookie with the attributes it was set with: Secure on https, not on plain http at home.
func TestLogoutCookieFollowsTheConnection(t *testing.T) {
	t.Parallel()
	e := setup(t, func(d *Deps) { d.AllowedHosts = []string{"*"} })
	e.idp.PublicURL = "https://panel.example.org"
	for host, secure := range map[string]bool{"panel.example.org": true, "192.168.1.20:8780": false} {
		r := e.do("POST", "/api/auth/logout", nil, map[string]string{"Host": host}, e.login())
		if r.Code != 204 {
			t.Fatalf("%s: %d %s", host, r.Code, r.Body)
		}
		var c *http.Cookie
		for _, x := range (&http.Response{Header: r.H}).Cookies() {
			if x.Name == CookieName {
				c = x
			}
		}
		if c == nil || c.Secure != secure || !c.HttpOnly || c.SameSite == 0 || c.MaxAge != -1 {
			t.Errorf("%s: %q", host, r.H["Set-Cookie"])
		}
	}
}

// A session that knows the password alone ends with the first factor. One that survived adds no factor of its own.
func TestEnrolmentSessionAddsNothingToAFactor(t *testing.T) {
	t.Parallel()
	e := setup(t)
	e.newUser("ann", rbac.RoleViewer, rbac.AllScope)
	if err := e.rbac.SetRequireTwoFactor(nil, rbac.RoleViewer, true); err != nil {
		t.Fatal(err)
	}
	p := newPasskeyRig(e, e.userIDByName("ann"))
	ann, other := e.loginAs("ann", "a-long-enough-pass"), e.loginAs("ann", "a-long-enough-pass")
	// what the other session began before there was a factor
	begun := e.expect(e.do("POST", "/api/account/passkeys/begin", m{"name": "x"}, nil, other), 200, "")
	opts, err := virtualwebauthn.ParseAttestationOptions(string(begun.Body))
	if err != nil {
		t.Fatal(err)
	}
	answer := json.RawMessage(virtualwebauthn.CreateAttestationResponse(p.rp, p.auth, p.cred, *opts))
	theirs := decodeSecret(t, jsonOf(e.expect(e.do("POST", "/api/account/totp", m{}, nil, other), 200, "").Body)["secret"].(string))
	storetest.Fail(t, e.st, func(q string) bool {
		return strings.HasPrefix(q, "SELECT token_hash FROM auth_sessions WHERE user_id=? AND")
	})
	q := newPasskeyRig(e, e.userIDByName("ann"))
	r, _ := q.register(ann, "Laptop")
	storetest.Heal(e.st)
	e.expect(r, 201, "")
	if e.stage(other) != "enrol" {
		t.Fatal("the other session ended, so this test proves nothing")
	}
	e.expect(e.do("POST", "/api/account/totp/confirm", m{"code": mfa.Code(theirs, time.Now())}, nil, other), 409, "second_factor_exists")
	e.expect(e.do("POST", "/api/account/passkeys/finish", answer, nil, other), 409, "second_factor_exists")
	e.expect(e.do("POST", "/api/account/totp", m{}, nil, other), 409, "second_factor_exists")
	e.expect(e.do("POST", "/api/account/passkeys/begin", m{"name": "x"}, nil, other), 409, "second_factor_exists")
}
