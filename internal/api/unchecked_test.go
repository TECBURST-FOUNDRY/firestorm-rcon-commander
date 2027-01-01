// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/audit"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/mfa"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

// Steps whose error was not looked at: the answer, or the audit log, said they were done.

// The first second factor ends the other sessions, which know only the password. When that fails the person is told.
func TestFirstFactorSaysWhenTheOtherSessionsStay(t *testing.T) {
	t.Parallel()
	e := setup(t)
	ann := e.newUser("ann", rbac.RoleViewer, rbac.AllScope)
	other := e.loginAs("ann", "a-long-enough-pass")
	e.reauthIfNeeded(ann)
	secret := decodeSecret(t, jsonOf(e.expect(e.do("POST", "/api/account/totp", m{}, nil, ann), 200, "").Body)["secret"].(string))
	storetest.Fail(t, e.st, func(q string) bool {
		return strings.HasPrefix(q, "SELECT token_hash FROM auth_sessions WHERE user_id=?")
	})
	r := e.do("POST", "/api/account/totp/confirm", m{"code": mfa.Code(secret, time.Now())}, nil, ann)
	storetest.Heal(e.st)
	if r.Code < 500 {
		t.Errorf("answered %d %s although the other sessions live", r.Code, r.Body)
	}
	if r := e.do("GET", "/api/auth/me", nil, nil, other); r.Code != 200 {
		t.Fatalf("the other session ended, so this test proves nothing: %d", r.Code)
	}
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

// The cookie that ends the session has the same attributes as the one that started it.
func TestEveryOwnCookieFollowsTheConnection(t *testing.T) {
	t.Parallel()
	e := setup(t)
	e.idp.PublicURL = "https://panel.example.org"
	for host, secure := range map[string]bool{"panel.example.org": true, "192.168.1.20:8780": false} {
		w := httptest.NewRecorder()
		e.srv.setCookie(w, httptest.NewRequest("GET", "http://"+host+"/", nil), CookieName, "", "/", -1)
		c := w.Result().Cookies()[0]
		if c.Secure != secure || !c.HttpOnly || c.SameSite == 0 || c.MaxAge != -1 {
			t.Errorf("%s: %s", host, w.Header().Get("Set-Cookie"))
		}
	}
}
