// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package auth

import (
	"context"
	"errors"
	"testing"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/mfa"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

// A network database fails all the time. Each test makes one lookup fail and nothing else, so it is that lookup
// that is proven, not an earlier query that happened to fail first. A failure must refuse; it must never read as
// "no second factor", "no session", "local login on", "first start".

func unavailable(t *testing.T, err error) {
	t.Helper()
	if err == nil || !store.Unavailable(err) {
		t.Fatalf("want a database error (503), got %v", err)
	}
}

// The password of an account with a TOTP, while the lookup of the second factor fails: no session, no ticket.
func TestPasswordLoginOfAUserWithTOTPFailsClosedWhenTheSecondFactorCannotBeRead(t *testing.T) {
	t.Parallel()
	s, pw, _ := setup(t)
	now := fixedClock(s)
	withTOTP(t, s)
	*now = now.Add(mfa.Period * 1e9)
	storetest.FailTable(t, s.db, "totp", "passkeys")
	r, err := s.LoginWith(context.Background(), "1.2.3.4", "admin", pw, "")
	unavailable(t, err)
	if r.Token != "" || r.Device != "" || r.Pending != "" {
		t.Fatalf("a login came out of a failed lookup: %+v", r)
	}
	var n int
	s.db.DB.QueryRow(`SELECT COUNT(*) FROM auth_sessions`).Scan(&n) // the healed database
	storetest.Heal(s.db)
	s.db.DB.QueryRow(`SELECT COUNT(*) FROM auth_sessions`).Scan(&n)
	if n != 0 {
		t.Fatalf("%d session(s) were made", n)
	}
	// and nothing was counted against the client: the attempt that follows works
	if r, err := s.LoginWith(context.Background(), "1.2.3.4", "admin", pw, ""); err != nil || r.Pending == "" {
		t.Fatalf("after the database is back: %+v %v", r, err)
	}
}

func TestHasSecondFactorAnswersYesWhenUnreadable(t *testing.T) {
	t.Parallel()
	s, _, _ := setup(t)
	u, _ := s.UserByName("admin")
	if s.HasSecondFactor(u.ID) {
		t.Fatal("no factor was enrolled")
	}
	storetest.FailTable(t, s.db, "totp")
	if _, err := s.HasSecondFactorErr(u.ID); err == nil {
		t.Fatal("no error")
	}
	if !s.HasSecondFactor(u.ID) {
		t.Fatal("an unreadable factor table must read as protected, not as none")
	}
	if _, err := s.FactorsOf(u.ID); err == nil {
		t.Fatal("FactorsOf hid the failure")
	}
}

func TestSessionCheckRefusesAndSaysUnavailableWhenTheDatabaseFails(t *testing.T) {
	t.Parallel()
	s, pw, _ := setup(t)
	tok, _, err := s.Login("1.1.1.1", "admin", pw)
	if err != nil {
		t.Fatal(err)
	}
	if !s.Valid(tok) {
		t.Fatal("a fresh session is not valid")
	}
	storetest.FailTable(t, s.db, "auth_sessions")
	if s.Valid(tok) {
		t.Fatal("a session was accepted without the database")
	}
	if _, ok, err := s.UserOfErr(tok); ok || err == nil {
		t.Fatalf("UserOfErr: %v %v", ok, err)
	}
	if _, _, err := s.SessionOfErr(tok); err == nil {
		t.Fatal("SessionOfErr hid the failure")
	}
	if err := s.Logout(tok); err == nil {
		t.Fatal("a logout that did not happen reported success")
	}
	storetest.Heal(s.db)
	if !s.Valid(tok) {
		t.Fatal("the session ended by itself")
	}
}

func TestSetupStaysClosedWhenTheUserCountCannotBeRead(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	st, err := storetest.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	s, _, err := NewWithOptions(st, dir, Options{Cost: 4, Setup: true})
	if err != nil {
		t.Fatal(err)
	}
	if !s.SetupOpen() {
		t.Fatal("an empty install has its setup open")
	}
	storetest.FailTable(t, st, "users")
	if s.SetupOpen() {
		t.Fatal("the setup is open although the users cannot be counted")
	}
	if _, err := s.SetupOpenErr(); err == nil {
		t.Fatal("SetupOpenErr hid the failure")
	}
	_, err = s.CompleteSetup(s.setupCode, "boss", "", goodPW)
	unavailable(t, err)
	storetest.Heal(st)
	var n int
	st.DB.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&n)
	if n != 0 {
		t.Fatal("an account was made")
	}
}

func TestLocalLoginOffUnreadableRefusesThePasswordLogin(t *testing.T) {
	t.Parallel()
	s, pw, _ := setup(t)
	storetest.Fail(t, s.db, func(q string) bool { return q == `SELECT value FROM settings WHERE key=?` })
	if !s.LocalLoginOff() {
		t.Fatal("an unreadable local_login_off must read as off")
	}
	r, err := s.LoginWith(context.Background(), "1.1.1.1", "admin", pw, "")
	unavailable(t, err)
	if r.Token != "" {
		t.Fatal("a right password logged in although local_login_off could not be read")
	}
	if _, err := s.localAllowed("any"); err == nil {
		t.Fatal("localAllowed hid the failure")
	}
}

func TestCanLogInAndTheLockoutRuleNeverCountUnreadableAccounts(t *testing.T) {
	t.Parallel()
	s, _, _ := setup(t)
	u, _ := s.UserByName("admin")
	if !s.CanLogIn(u.ID) {
		t.Fatal("the admin can log in")
	}
	storetest.FailTable(t, s.db, "users")
	ok, err := s.CanLogInErr(u.ID)
	if ok || err == nil {
		t.Fatalf("CanLogInErr: %v %v", ok, err)
	}
}

func TestInviteAndTokenLookupsFailClosed(t *testing.T) {
	t.Parallel()
	s, _, _ := setup(t)
	admin, _ := s.UserByName("admin")
	u, err := s.CreateUser("newbie", "", goodPW)
	if err != nil {
		t.Fatal(err)
	}
	tok, _, err := s.CreateInvite(u.ID, admin)
	if err != nil {
		t.Fatal(err)
	}
	storetest.FailTable(t, s.db, "invites")
	if _, _, err := s.LookupInvite(tok, nil); err == nil || errors.Is(err, ErrInviteInvalid) {
		t.Fatalf("a failed lookup of an invite must be the database error, not a verdict: %v", err)
	}
	storetest.Heal(s.db)
	_, secret, err := s.CreateToken("t", admin.ID, admin.Username, 0)
	if err != nil {
		t.Fatal(err)
	}
	storetest.FailTable(t, s.db, "api_tokens")
	if _, ok, err := s.TokenOf(secret); ok || err == nil {
		t.Fatalf("TokenOf: %v %v", ok, err)
	}
}

// The same TOTP step used by two requests at once succeeds once; the same recovery code too.
func TestTOTPStepAndRecoveryCodeWorkOnceUnderConcurrency(t *testing.T) {
	s, _, _ := setup(t)
	now := fixedClock(s)
	uid, secret := withTOTP(t, s)
	*now = now.Add(mfa.Period * 1e9)
	code := mfa.Code(secret, *now)
	codes, err := s.NewRecoveryCodes(uid)
	if err != nil {
		t.Fatal(err)
	}
	const n = 12
	for name, try := range map[string]func() bool{
		"totp":     func() bool { ok, _ := s.checkTOTP(uid, code); return ok },
		"recovery": func() bool { ok, _ := s.useRecovery(uid, codes[0]); return ok },
	} {
		wins := make(chan bool, n)
		start := make(chan struct{})
		for i := 0; i < n; i++ {
			go func() { <-start; wins <- try() }()
		}
		close(start)
		got := 0
		for i := 0; i < n; i++ {
			if <-wins {
				got++
			}
		}
		if got != 1 {
			t.Fatalf("%s: %d of %d simultaneous uses succeeded, want exactly 1", name, got, n)
		}
	}
}

// One invite link used by several requests at once opens one account.
func TestInviteIsUsedOnceUnderConcurrency(t *testing.T) {
	s, _, _ := setup(t)
	admin, _ := s.UserByName("admin")
	u, _ := s.CreateUser("newbie", "", goodPW)
	tok, _, err := s.CreateInvite(u.ID, admin)
	if err != nil {
		t.Fatal(err)
	}
	const n = 8
	res := make(chan error, n)
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		go func() {
			<-start
			_, err := s.AcceptInvite(context.Background(), tok, "another-long-password-1", nil)
			res <- err
		}()
	}
	close(start)
	ok := 0
	for i := 0; i < n; i++ {
		if err := <-res; err == nil {
			ok++
		}
	}
	if ok != 1 {
		t.Fatalf("%d accepts succeeded, want exactly 1", ok)
	}
}

// A role may require a second factor the account does not have. When that cannot be read the login stops: a full
// session would skip the rule.
func TestPasswordLoginFailsClosedWhenTheTwoFactorRuleCannotBeRead(t *testing.T) {
	t.Parallel()
	s, pw, _ := setup(t)
	broken := errors.New("the database did not answer")
	s.TwoFactorRequired = func(string) (bool, error) { return false, broken }
	r, err := s.LoginWith(context.Background(), "1.2.3.4", "admin", pw, "")
	if !errors.Is(err, broken) || r.Token != "" {
		t.Fatalf("a login came out of an unknown rule: %+v %v", r, err)
	}
	s.TwoFactorRequired = func(string) (bool, error) { return true, nil }
	if r, err := s.LoginWith(context.Background(), "1.2.3.4", "admin", pw, ""); err != nil || r.Stage != StageEnrol {
		t.Fatalf("with the rule readable: %+v %v", r, err)
	}
}
