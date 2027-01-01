// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package auth

import (
	"context"
	"encoding/base32"
	"fmt"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/mfa"
)

// Review of PR #54, finding I1: a known password gave about 4,000 TOTP guesses a day per account, through the login
// step and through reauth with a stolen cookie. Now an account holds at most SecondFactorCap wrong TOTP or recovery
// answers per SecondFactorWindow, counted together, whatever the client.

func victimWithTOTP(t *testing.T, s *Service) (uid string, secret []byte) {
	t.Helper()
	u, err := s.CreateUser("victim", "", "victim-password-123")
	if err != nil {
		t.Fatal(err)
	}
	b32, _, err := s.BeginTOTP(u.ID, "victim", "RCON Commander")
	if err != nil {
		t.Fatal(err)
	}
	secret, _ = base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(b32)
	if err := s.ConfirmTOTP(u.ID, mfa.Code(secret, s.Now())); err != nil {
		t.Fatal(err)
	}
	return u.ID, secret
}

// wrongTOTP is a code that is none of the three the window accepts.
func wrongTOTP(secret []byte, now time.Time) string {
	bad := map[string]bool{}
	for d := -2; d <= 2; d++ {
		bad[mfa.Code(secret, now.Add(time.Duration(d)*mfa.Period*time.Second))] = true
	}
	for i := 0; ; i++ {
		if c := fmt.Sprintf("%06d", i); !bad[c] {
			return c
		}
	}
}

func TestTOTPGuessesPerDayAreCappedThroughLogin(t *testing.T) {
	t.Parallel()
	s, _, _ := setup(t)
	now := fixedClock(s)
	victimWithTOTP(t, s)
	start := *now
	guesses, n := 0, 0
	for now.Sub(start) < 24*time.Hour {
		n++
		client := fmt.Sprintf("2001:db8:%x:%x::1", n>>16, n&0xffff) // a new IPv6 /64 each time: no client limit binds
		r, err := s.LoginWith(context.Background(), client, "victim", "victim-password-123", "")
		if err != nil || r.Pending == "" {
			t.Fatalf("password step refused after %d guesses: %v %+v", guesses, err, r)
		}
		st, _, err := s.BeginStep2(r.Pending, client)
		if err != nil { // the username gate paces the guesses (at most MaxDelay)
			*now = now.Add(s.MaxDelay + time.Second)
			continue
		}
		if _, locked := st.Locked(); locked {
			*now = now.Add(time.Hour)
			continue
		}
		secret := secretOf(t, s, st.User().ID)
		if one(st.CheckTOTP(wrongTOTP(secret, *now))) {
			t.Fatal("a wrong code was accepted")
		}
		st.Fail()
		guesses++
	}
	t.Logf("%d wrong guesses in 24h through the login step", guesses)
	if guesses > SecondFactorCap {
		t.Fatalf("%d wrong TOTP guesses in 24 hours, the cap is %d", guesses, SecondFactorCap)
	}
}

func secretOf(t *testing.T, s *Service, uid string) []byte {
	t.Helper()
	sec, _, ok, _ := s.totpSecret(uid, 1)
	if !ok {
		t.Fatal("no totp")
	}
	return sec
}

func TestTOTPGuessesPerDayAreCappedThroughReauth(t *testing.T) {
	t.Parallel()
	s, _, _ := setup(t)
	now := fixedClock(s)
	uid, secret := victimWithTOTP(t, s)
	u, _ := s.UserByID(uid)
	sess, err := s.startSessionStage(u, s.mustHash(u.ID), SessionTTL, "password", StageFull)
	if err != nil {
		t.Fatal(err)
	}
	start := *now
	guesses, n := 0, 0
	for now.Sub(start) < 24*time.Hour {
		n++
		client := fmt.Sprintf("2001:db8:%x:%x::1", n>>16, n&0xffff)
		switch err := s.Reauth(context.Background(), sess.Token, client, "totp", wrongTOTP(secret, *now)); err {
		case ErrBadCode:
			guesses++
		case ErrThrottled:
			*now = now.Add(time.Second)
		case ErrSecondLocked:
			*now = now.Add(10 * time.Minute)
		default:
			t.Fatalf("unexpected %v", err)
		}
	}
	t.Logf("%d wrong guesses in 24h through reauth", guesses)
	if guesses > SecondFactorCap {
		t.Fatalf("%d wrong TOTP guesses in 24 hours through reauth, the cap is %d", guesses, SecondFactorCap)
	}
}

func TestLockedAccountRefusesTOTPButNotRecoveryAndOpensAfterTheWindow(t *testing.T) {
	t.Parallel()
	s, _, _ := setup(t)
	now := fixedClock(s)
	uid, secret := victimWithTOTP(t, s)
	codes, err := s.NewRecoveryCodes(uid)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := s.UserByID(uid)
	sess, _ := s.startSessionStage(u, s.mustHash(u.ID), SessionTTL, "password", StageFull)
	var locks []string
	s.OnSecondLocked = func(id string) { locks = append(locks, id) }
	// half of the cap through reauth, half through the login step: one counter
	for i := 0; i < SecondFactorCap/2; i++ {
		*now = now.Add(time.Minute)
		if err := s.Reauth(context.Background(), sess.Token, fmt.Sprintf("10.0.0.%d", i), "totp", wrongTOTP(secret, *now)); err != ErrBadCode {
			t.Fatalf("reauth %d: %v", i, err)
		}
	}
	for i := 0; i < SecondFactorCap/2; i++ {
		*now = now.Add(time.Minute)
		client := fmt.Sprintf("10.1.0.%d", i)
		r, err := s.LoginWith(context.Background(), client, "victim", "victim-password-123", "")
		if err != nil {
			t.Fatal(err)
		}
		st, _, err := s.BeginStep2(r.Pending, client)
		if err != nil {
			t.Fatal(err)
		}
		if _, locked := st.Locked(); locked {
			t.Fatalf("locked after %d of %d", SecondFactorCap/2+i, SecondFactorCap)
		}
		if one(st.CheckTOTP(wrongTOTP(secret, *now))) {
			t.Fatal("accepted")
		}
		st.Fail()
	}
	if len(locks) != 1 || locks[0] != uid {
		t.Fatalf("the lock is reported once, got %v", locks)
	}
	// the right code is refused now, by login and by reauth
	*now = now.Add(mfa.Period * time.Second)
	right := mfa.Code(secret, *now)
	if err := s.Reauth(context.Background(), sess.Token, "10.2.0.1", "totp", right); err != ErrSecondLocked {
		t.Fatalf("reauth with the right code of a locked account: %v", err)
	}
	until, locked := s.SecondLock(uid)
	if !locked || until.Sub(*now) <= 0 || until.Sub(*now) > SecondFactorWindow {
		t.Fatalf("lock state: %v %v", until, locked)
	}
	r, err := s.LoginWith(context.Background(), "10.2.0.2", "victim", "victim-password-123", "")
	if err != nil || r.Pending == "" {
		t.Fatalf("the password step of a locked account must work: %v %+v", err, r)
	}
	st, _, err := s.BeginStep2(r.Pending, "10.2.0.2")
	if err != nil {
		t.Fatal(err)
	}
	if retry, locked := st.Locked(); !locked || retry <= 0 {
		t.Fatal("the second step does not know the account is locked")
	}
	if one(st.CheckTOTP(right)) {
		t.Fatal("a locked account took a TOTP code")
	}
	// recovery codes are not guessable: they still work, at login and at reauth
	if !one(st.CheckRecovery(codes[0])) {
		t.Fatal("a recovery code was refused by a locked account")
	}
	if _, err := st.Done("password+recovery"); err != nil {
		t.Fatal(err)
	}
	if err := s.Reauth(context.Background(), sess.Token, "10.2.0.3", "recovery", codes[1]); err != nil {
		t.Fatalf("recovery reauth of a locked account: %v", err)
	}
	// wrong recovery answers do not unlock and do not report the lock a second time
	if err := s.Reauth(context.Background(), sess.Token, "10.2.0.4", "recovery", "AAAA-AAAA-AAAA-AAAA"); err != ErrBadCode {
		t.Fatalf("%v", err)
	}
	if len(locks) != 1 {
		t.Fatalf("locks reported: %v", locks)
	}
	// the window ends: TOTP works again
	*now = now.Add(SecondFactorWindow + time.Minute)
	if err := s.Reauth(context.Background(), sess.Token, "10.2.0.5", "totp", mfa.Code(secret, *now)); err != nil {
		t.Fatalf("after the window: %v", err)
	}
}

func TestWrongRecoveryAnswersCountTowardsTheCap(t *testing.T) {
	t.Parallel()
	s, _, _ := setup(t)
	now := fixedClock(s)
	uid, secret := victimWithTOTP(t, s)
	s.NewRecoveryCodes(uid)
	u, _ := s.UserByID(uid)
	sess, _ := s.startSessionStage(u, s.mustHash(u.ID), SessionTTL, "password", StageFull)
	for i := 0; i < SecondFactorCap; i++ {
		*now = now.Add(time.Minute)
		if err := s.Reauth(context.Background(), sess.Token, fmt.Sprintf("10.0.0.%d", i), "recovery", "AAAA-AAAA-AAAA-AAAA"); err != ErrBadCode {
			t.Fatalf("%d: %v", i, err)
		}
	}
	if _, locked := s.SecondLock(uid); !locked {
		t.Fatal("recovery guesses are not counted")
	}
	*now = now.Add(mfa.Period * time.Second)
	if err := s.Reauth(context.Background(), sess.Token, "10.9.0.1", "totp", mfa.Code(secret, *now)); err != ErrSecondLocked {
		t.Fatalf("%v", err)
	}
}

func TestResetTwoFactorClearsTheLock(t *testing.T) {
	t.Parallel()
	s, _, _ := setup(t)
	now := fixedClock(s)
	uid, secret := victimWithTOTP(t, s)
	u, _ := s.UserByID(uid)
	sess, _ := s.startSessionStage(u, s.mustHash(u.ID), SessionTTL, "password", StageFull)
	for i := 0; i < SecondFactorCap; i++ {
		*now = now.Add(time.Minute)
		s.Reauth(context.Background(), sess.Token, fmt.Sprintf("10.0.0.%d", i), "totp", wrongTOTP(secret, *now))
	}
	if _, locked := s.SecondLock(uid); !locked {
		t.Fatal("not locked")
	}
	if err := s.ResetTwoFactor(uid); err != nil {
		t.Fatal(err)
	}
	if _, locked := s.SecondLock(uid); locked {
		t.Fatal("an admin reset leaves the account locked")
	}
}

// Review of PR #54, finding I2: a provider login marks the session fresh, a password login does not count as an
// explicit reauth (minor 3).
func TestSessionFreshnessByKindOfLogin(t *testing.T) {
	t.Parallel()
	s, _, _ := setup(t)
	now := fixedClock(s)
	s.ProviderUsable = func(string) bool { return true }
	pu, _, err := s.ProviderUser("idp", "sub-1", "P")
	if err != nil {
		t.Fatal(err)
	}
	tok, _, err := s.SessionFor(pu, false)
	if err != nil {
		t.Fatal(err)
	}
	if !s.Fresh(tok) {
		t.Fatal("a provider login is not fresh")
	}
	*now = now.Add(FreshTTL + time.Second)
	if s.Fresh(tok) {
		t.Fatal("fresh for longer than FreshTTL")
	}
	u, _ := s.CreateUser("pwuser", "", "password-long-enough")
	lr, err := s.LoginWith(context.Background(), "1.2.3.4", "pwuser", "password-long-enough", "")
	if err != nil {
		t.Fatal(err)
	}
	if !s.Fresh(lr.Token) {
		t.Fatal("a password login is not fresh")
	}
	if s.Reauthed(lr.Token) {
		t.Fatal("the login itself counts as an explicit reauth")
	}
	if err := s.Reauth(context.Background(), lr.Token, "1.2.3.4", "password", "password-long-enough"); err != nil {
		t.Fatal(err)
	}
	if !s.Reauthed(lr.Token) {
		t.Fatal("a reauth is not an explicit reauth")
	}
	_ = u
}

func TestReauthByProviderOnlyForTheSameIdentity(t *testing.T) {
	t.Parallel()
	s, _, _ := setup(t)
	now := fixedClock(s)
	s.ProviderUsable = func(string) bool { return true }
	pu, _, _ := s.ProviderUser("idp", "sub-1", "P")
	other, _, _ := s.ProviderUser("idp", "sub-2", "Q")
	tok, _, _ := s.SessionFor(pu, false)
	*now = now.Add(time.Hour)
	if s.Fresh(tok) {
		t.Fatal("still fresh")
	}
	sid, ok := s.SessionRef(tok)
	if !ok {
		t.Fatal("no session ref")
	}
	if s.ReauthProvider(sid, other.ID) || s.Fresh(tok) {
		t.Fatal("another identity made the session fresh")
	}
	if !s.ReauthProvider(sid, pu.ID) || !s.Fresh(tok) {
		t.Fatal("the same identity did not")
	}
}

// The command line reset runs in another process and cannot clear the counter of the running commander; enrolling a
// new authenticator starts clean, since the wrong answers were guesses at the old secret.
func TestNewTOTPEnrolmentStartsWithoutTheOldLock(t *testing.T) {
	t.Parallel()
	s, _, _ := setup(t)
	now := fixedClock(s)
	uid, secret := victimWithTOTP(t, s)
	u, _ := s.UserByID(uid)
	sess, _ := s.startSessionStage(u, s.mustHash(u.ID), SessionTTL, "password", StageFull)
	for i := 0; i < SecondFactorCap; i++ {
		*now = now.Add(time.Minute)
		s.Reauth(context.Background(), sess.Token, fmt.Sprintf("10.0.0.%d", i), "totp", wrongTOTP(secret, *now))
	}
	if _, locked := s.SecondLock(uid); !locked {
		t.Fatal("not locked")
	}
	s.db.DB.Exec(`DELETE FROM totp WHERE user_id=?`, uid) // what -reset-two-factor does, in another process
	b32, _, err := s.BeginTOTP(uid, "victim", "RCON Commander")
	if err != nil {
		t.Fatal(err)
	}
	fresh, _ := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(b32)
	if err := s.ConfirmTOTP(uid, mfa.Code(fresh, s.Now())); err != nil {
		t.Fatal(err)
	}
	if _, locked := s.SecondLock(uid); locked {
		t.Fatal("a new authenticator starts locked")
	}
}

// Wrong recovery codes at the login step count towards the cap of the account, like those of a reauth.
func TestWrongRecoveryCodesAtTheLoginStepCountTowardsTheCap(t *testing.T) {
	t.Parallel()
	s, _, _ := setup(t)
	now := fixedClock(s)
	uid, _ := victimWithTOTP(t, s)
	for i := 0; i < SecondFactorCap; i++ {
		*now = now.Add(s.MaxDelay + time.Second) // the gate of the username paces them
		client := fmt.Sprintf("2001:db8:%x::1", i)
		r, err := s.LoginWith(context.Background(), client, "victim", "victim-password-123", "")
		if err != nil || r.Pending == "" {
			t.Fatalf("password step %d: %v %+v", i, err, r)
		}
		st, _, err := s.BeginStep2(r.Pending, client)
		if err != nil {
			t.Fatalf("second step %d: %v", i, err)
		}
		if _, locked := st.Locked(); locked {
			t.Fatalf("locked after %d wrong codes, the cap is %d", i, SecondFactorCap)
		}
		if one(st.CheckRecovery("AAAAA-AAAAA")) {
			t.Fatal("a wrong recovery code was accepted")
		}
		st.Fail()
	}
	if s.secondRetry(uid) <= 0 {
		t.Fatalf("%d wrong recovery codes did not lock the account", SecondFactorCap)
	}
}
