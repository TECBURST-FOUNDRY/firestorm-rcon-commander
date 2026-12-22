// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
	"strings"
	"testing"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

// Fix round 1 of the PostgreSQL PR: tests that need "one statement fails, the others work" (storetest.FailNth).

func failDeleteOfSessions(t *testing.T, e *testEnv, n int) {
	storetest.FailNth(t, e.st, n, func(q string) bool { return strings.Contains(q, "DELETE FROM auth_sessions") })
}

// S3: switching password login off is one transaction. When ending the sessions fails, the switch is not set
// either; the retry does the whole work.
func TestLocalLoginOffIsOneTransactionAndTheRetryFinishesIt(t *testing.T) {
	w := newWorld(t)
	failDeleteOfSessions(t, w.testEnv, 1)
	w.expect(w.do("PUT", "/api/auth/local-login", m{"enabled": false}, nil, w.admin), 503, "internal")
	if off, err := w.au.LocalLoginOffErr(); off || err != nil {
		t.Fatalf("the switch stayed set although the sessions were not ended: %v %v", off, err)
	}
	w.expect(w.do("GET", "/api/auth/me", nil, nil, w.viewer), 200, "")
	w.expect(w.do("PUT", "/api/auth/local-login", m{"enabled": false}, nil, w.admin), 200, "")
	w.expect(w.do("GET", "/api/auth/me", nil, nil, w.viewer), 401, "")
}

// S3: a repeated call with the switch already off ends the sessions that are left.
func TestLocalLoginOffAgainEndsTheSessionsThatAreLeft(t *testing.T) {
	w := newWorld(t)
	if err := w.st.SetSetting("local_login_off", "1"); err != nil { // what an interrupted call left behind
		t.Fatal(err)
	}
	w.expect(w.do("GET", "/api/auth/me", nil, nil, w.viewer), 200, "")
	w.expect(w.do("PUT", "/api/auth/local-login", m{"enabled": false}, nil, w.admin), 200, "")
	w.expect(w.do("GET", "/api/auth/me", nil, nil, w.viewer), 401, "")
}

// S4: disabling a user is one transaction: when ending the invites fails, the account is not disabled either, and
// the retry ends the sessions and tokens too. A repeated call on an account that is disabled already does the rest.
func TestDisablingAUserIsOneTransactionAndTheRetryFinishesIt(t *testing.T) {
	w := newWorld(t)
	id := w.userID("viewer")
	tok, secret, err := w.au.CreateToken("t", id, "test", 0)
	if err != nil || secret == "" {
		t.Fatal(err)
	}
	storetest.FailNth(t, w.st, 1, func(q string) bool { return strings.Contains(q, "UPDATE invites") })
	w.expect(w.do("PATCH", "/api/users/"+id, m{"disabled": true}, nil, w.admin), 503, "internal")
	if u, _, _ := w.au.UserByIDErr(id); u.Disabled {
		t.Fatal("the account was disabled although ending its invites failed")
	}
	w.expect(w.do("GET", "/api/auth/me", nil, nil, w.viewer), 200, "")
	w.expect(w.do("PATCH", "/api/users/"+id, m{"disabled": true}, nil, w.admin), 200, "")
	w.expect(w.do("GET", "/api/auth/me", nil, nil, w.viewer), 401, "")
	toks, _ := w.au.Tokens(id, false)
	for _, x := range toks {
		if x.ID == tok.ID && x.RevokedAt.IsZero() {
			t.Fatal("the token of a disabled account lives")
		}
	}
}

func TestDisablingADisabledUserEndsWhatIsLeft(t *testing.T) {
	w := newWorld(t)
	id := w.userID("viewer")
	tok, _, _ := w.au.CreateToken("t", id, "test", 0)
	if _, err := w.st.DB.Exec(`UPDATE users SET disabled=1 WHERE id=?`, id); err != nil { // what an interrupted call left
		t.Fatal(err)
	}
	w.expect(w.do("PATCH", "/api/users/"+id, m{"disabled": true}, nil, w.admin), 200, "")
	w.expect(w.do("GET", "/api/auth/me", nil, nil, w.viewer), 401, "")
	toks, _ := w.au.Tokens(id, false)
	for _, x := range toks {
		if x.ID == tok.ID && x.RevokedAt.IsZero() {
			t.Fatal("the token survived the second disable")
		}
	}
}

// S11: every lookup of the session answers 503 when it fails, not only the first one (a 401 logs the person out).
func TestEachSessionLookupFailureIs503(t *testing.T) {
	e := setup(t)
	cookie := e.login()
	for n := 1; n <= 4; n++ {
		storetest.FailNthTable(t, e.st, n, "auth_sessions")
		r := e.do("GET", "/api/servers", nil, nil, cookie)
		if r.Code != 503 {
			t.Fatalf("the %dth statement on auth_sessions failing: %d %s", n, r.Code, r.Body)
		}
		storetest.Heal(e.st)
		if r := e.do("GET", "/api/servers", nil, nil, cookie); r.Code != 200 {
			t.Fatalf("the session ended by itself after failure %d: %d", n, r.Code)
		}
	}
}

// S11: the actor lookup of an admin change failing is 503, not 401.
func TestAdminChangeAnswers503WhenTheActorCannotBeLookedUp(t *testing.T) {
	e := setup(t)
	cookie := e.login()
	storetest.FailNth(t, e.st, 1, func(q string) bool { return strings.Contains(q, "FROM users WHERE id=?") })
	r := e.do("PUT", "/api/auth/local-login", m{"enabled": true}, nil, cookie)
	if r.Code != 503 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
}

// S11: an invite lookup that hits a database failure is 503 and does not count as a guess.
func TestInviteLookupFailureIs503AndIsNotAGuess(t *testing.T) {
	w := newWorld(t)
	id := w.userID("viewer")
	tok := jm(t, w.expect(w.do("POST", "/api/users/"+id+"/invite", nil, nil, w.admin), 201, ""))["token"].(string)
	storetest.FailNthTable(t, w.st, 1, "invites")
	r := w.do("POST", "/api/invite/lookup", m{"token": tok}, nil, "")
	if r.Code != 503 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	storetest.Heal(w.st)
	for i := 0; i < 20; i++ { // were the failure counted as a guess, the client would be blocked by now
		if r := w.do("POST", "/api/invite/lookup", m{"token": tok}, nil, ""); r.Code != 200 {
			t.Fatalf("lookup %d: %d %s", i, r.Code, r.Body)
		}
	}
}

// S12: logins that met an unreadable local_login_off are no attempts: after the database is back the right password
// logs in (five of them used to lock the pair).
func TestFailedLookupsDoNotCountAsLoginAttempts(t *testing.T) {
	e := setup(t)
	storetest.Fail(t, e.st, func(q string) bool { return q == `SELECT value FROM settings WHERE key=?` })
	for i := 0; i < 8; i++ {
		if r := e.do("POST", "/api/auth/login", map[string]string{"username": "admin", "password": e.pw}, nil, ""); r.Code != 503 {
			t.Fatalf("attempt %d: %d %s", i, r.Code, r.Body)
		}
	}
	storetest.Heal(e.st)
	if r := e.do("POST", "/api/auth/login", map[string]string{"username": "admin", "password": e.pw}, nil, ""); r.Code != 204 && r.Code != 200 {
		t.Fatalf("the right password after the outage: %d %s", r.Code, r.Body)
	}
}

// S12: the second step the same: a code that could not be checked is no attempt.
func TestFailedSecondStepLookupsDoNotCountAsAttempts(t *testing.T) {
	e := setup(t)
	ann := e.newUser("ann", rbac.RoleViewer, rbac.AllScope)
	secret, _, _ := e.enrolTOTP(ann)
	r := e.loginRaw("ann", "a-long-enough-pass", nil)
	tk := setCookie(r, TicketCookieName)
	if tk == "" {
		t.Fatalf("no ticket: %d %s", r.Code, r.Body)
	}
	storetest.FailTable(t, e.st, "totp")
	for i := 0; i < 8; i++ {
		if r := e.do("POST", "/api/auth/2fa", map[string]string{"method": "totp", "code": nextStepCode(secret)}, ticketHdr(tk), ""); r.Code != 503 {
			t.Fatalf("attempt %d: %d %s", i, r.Code, r.Body)
		}
	}
	storetest.Heal(e.st)
	if r := e.do("POST", "/api/auth/2fa", map[string]string{"method": "totp", "code": nextStepCode(secret)}, ticketHdr(tk), ""); r.Code != 204 {
		t.Fatalf("the right code after the outage: %d %s", r.Code, r.Body)
	}
}

// M7: credentials that cannot be read are an error (the answer is 503), not an empty list (which counted and audited
// a failed second factor).
func TestCredsOfReportsAFailedLookup(t *testing.T) {
	e := setup(t)
	cookie := e.login()
	u, _ := e.au.UserByName("admin")
	if _, err := e.au.AddPasskey(u.ID, "key", "cred-1", "{}"); err != nil {
		t.Fatal(err)
	}
	storetest.FailTable(t, e.st, "passkeys")
	if _, err := e.srv.credsOf(u.ID); err == nil {
		t.Fatal("a failed lookup was returned as an empty list")
	}
	storetest.Heal(e.st)
	if _, err := e.srv.credsOf(u.ID); err != nil {
		t.Fatal(err)
	}
	// the begin of a passkey reauth refuses with 503 while the lookup fails
	storetest.FailTable(t, e.st, "passkeys")
	if r := e.do("POST", "/api/account/reauth/passkey/begin", nil, nil, cookie); r.Code != 503 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
}
