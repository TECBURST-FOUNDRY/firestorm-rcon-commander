// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package auth

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/mfa"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

// Round 3, point 1: after -reset-password a passkey alone no longer opens the account. The passkey itself stays (it is a
// second factor), only "log in with the passkey alone" ends.
func TestHostPasswordResetEndsPasskeyOnlyLogin(t *testing.T) {
	s, _, _ := setup(t)
	u, _ := s.UserByName("admin")
	if _, err := s.AddPasskey(u.ID, "a key", "cred-x", "{}"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetPasskeyLogin(u.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PasskeySession(u.ID); err != nil {
		t.Fatalf("before the reset the passkey logs in: %v", err)
	}
	tok, _, err := s.HostPasswordReset(u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if r, err := s.PasskeySession(u.ID); err == nil {
		t.Fatalf("a passkey alone opened the account after -reset-password: %+v", r)
	}
	f, err := s.FactorsOf(u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if f.PasskeyLogin || f.Passkeys != 1 {
		t.Fatalf("passkey login must be off and the passkey kept as a second factor: %+v", f)
	}
	// the link still works; the passkey is the second factor now, so the link opens no session by itself
	r, err := s.AcceptInvite(context.Background(), tok, "a-brand-new-password-1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if r.Token != "" {
		t.Fatal("the link opened a session although a second factor exists")
	}
	if _, err := s.PasskeySession(u.ID); err == nil {
		t.Fatal("passkey login came back by itself")
	}
}

// Round 3, point 7: an account that never had a password (invited, link not used) keeps its empty hash. A hash of
// a thrown-away value would make it count as somebody who can log in.
func TestHostPasswordResetKeepsTheEmptyHashOfAnInvitedAccount(t *testing.T) {
	s, _, _ := setup(t)
	u, err := s.CreateInvitedUser("second", "")
	if err != nil {
		t.Fatal(err)
	}
	if s.CanLogIn(u.ID) {
		t.Fatal("an invited account without a password counts as able to log in")
	}
	tok, _, err := s.HostPasswordReset(u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if h, err := s.passwordHash(u.ID); err != nil || h != "" {
		t.Fatalf("the hash of an account without a password was set: %q %v", h, err)
	}
	if s.CanLogIn(u.ID) {
		t.Fatal("the reset made an account without a password count as able to log in")
	}
	if _, err := s.AcceptInvite(context.Background(), tok, "a-brand-new-password-1", nil); err != nil {
		t.Fatalf("the host's link does not work: %v", err)
	}
	if !s.CanLogIn(u.ID) {
		t.Fatal("after the link the account cannot log in")
	}
}

// bothFactors gives the admin an authenticator app and a passkey, and returns its id, the app's secret and the id of
// the passkey.
func bothFactors(t *testing.T, s *Service) (uid string, secret []byte, passkey int64) {
	t.Helper()
	uid, secret = withTOTP(t, s)
	pk, err := s.AddPasskey(uid, "key", "cred-both", "{}")
	if err != nil {
		t.Fatal(err)
	}
	return uid, secret, pk
}

// secondStep starts the login of the admin up to the second step.
func secondStep(t *testing.T, s *Service, pw string) *Step2 {
	t.Helper()
	r, err := s.LoginWith(context.Background(), "1.2.3.4", "admin", pw, "")
	if err != nil || r.Pending == "" {
		t.Fatalf("%+v %v", r, err)
	}
	st, _, err := s.BeginStep2(r.Pending, "1.2.3.4")
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// Round 3, point 6: the second step opens a session only while the factor it used exists, whichever factor that was
// (secondNeedOf). Each case has an account with BOTH factors; only the one that was used goes while the login runs.
func TestSecondStepNeedsTheFactorItUsed(t *testing.T) {
	t.Run("authenticator code, the app goes", func(t *testing.T) {
		s, pw, _ := setup(t)
		now := fixedClock(s)
		uid, secret, _ := bothFactors(t, s)
		*now = now.Add(mfa.Period * time.Second)
		st := secondStep(t, s, pw)
		if !one(st.CheckTOTP(mfa.Code(secret, s.Now()))) {
			t.Fatal("the code was refused")
		}
		if err := s.RemoveTOTP(uid); err != nil {
			t.Fatal(err)
		}
		if res, err := st.Done("password+totp"); err != ErrInvalid || res.Token != "" || sessionsOf(s, uid) != 0 {
			t.Fatalf("a code of an app that is gone opened a session: %+v %v", res, err)
		}
	})
	t.Run("passkey, the passkey goes", func(t *testing.T) {
		s, pw, _ := setup(t)
		now := fixedClock(s)
		uid, _, pk := bothFactors(t, s)
		*now = now.Add(mfa.Period * time.Second)
		st := secondStep(t, s, pw)
		if ok, err := s.RemovePasskey(uid, pk); err != nil || !ok {
			t.Fatal(ok, err)
		}
		if res, err := st.Done("password+passkey"); err != ErrInvalid || res.Token != "" || sessionsOf(s, uid) != 0 {
			t.Fatalf("an answer of a passkey that is gone opened a session: %+v %v", res, err)
		}
	})
	t.Run("recovery code, one factor of two goes: the login stands, both go: it ends", func(t *testing.T) {
		s, pw, _ := setup(t)
		now := fixedClock(s)
		uid, _, pk := bothFactors(t, s)
		codes, err := s.NewRecoveryCodes(uid)
		if err != nil {
			t.Fatal(err)
		}
		*now = now.Add(mfa.Period * time.Second)
		st := secondStep(t, s, pw)
		if !one(st.CheckRecovery(codes[0])) {
			t.Fatal("the recovery code was refused")
		}
		if err := s.RemoveTOTP(uid); err != nil { // the passkey is left: a recovery code belongs to either
			t.Fatal(err)
		}
		if res, err := st.Done("password+recovery"); err != nil || res.Token == "" {
			t.Fatalf("a recovery code with a factor left was refused: %+v %v", res, err)
		}
		// the same, but nothing is left
		st = secondStep(t, s, pw)
		if !one(st.CheckRecovery(codes[1])) {
			t.Fatal("the second recovery code was refused")
		}
		if _, err := s.RemovePasskey(uid, pk); err != nil {
			t.Fatal(err)
		}
		if res, err := st.Done("password+recovery"); err != ErrInvalid || res.Token != "" {
			t.Fatalf("a recovery code of an account without factors opened a session: %+v %v", res, err)
		}
	})
}

// Round 3, point 6: a promotion needs a second factor. Without one (the factors were removed) it is refused, and also
// when they go between the check and the insert of the session.
func TestPromoteAfterTheFactorsWereRemoved(t *testing.T) {
	enrolSession := func(t *testing.T) (*Service, string, string) {
		s, pw, _ := setup(t)
		fixedClock(s)
		s.TwoFactorRequired = func(string) (bool, error) { return true, nil }
		r, err := s.LoginWith(context.Background(), "1.1.1.1", "admin", pw, "")
		if err != nil || r.Stage != StageEnrol {
			t.Fatalf("%+v %v", r, err)
		}
		uid, _ := withTOTP(t, s)
		return s, uid, r.Token
	}
	t.Run("removed before", func(t *testing.T) {
		s, uid, tok := enrolSession(t)
		if err := s.ResetTwoFactor(uid); err != nil {
			t.Fatal(err)
		}
		if res, err := s.Promote(tok); err != ErrInvalid || res.Token != "" {
			t.Fatalf("promoted without a factor: %+v %v", res, err)
		}
	})
	t.Run("removed in between", func(t *testing.T) {
		s, uid, tok := enrolSession(t)
		hit, release := storetest.PauseAfter(t, func(q string) bool { return strings.Contains(q, "SELECT password_hash FROM users WHERE id=?") })
		type out struct {
			r   LoginResult
			err error
		}
		done := make(chan out, 1)
		go func() {
			r, err := s.Promote(tok)
			done <- out{r, err}
		}()
		<-hit
		if err := s.ResetTwoFactor(uid); err != nil {
			t.Error(err)
		}
		release()
		o := <-done
		if o.err != ErrInvalid || o.r.Token != "" {
			t.Fatalf("promoted after the factors went in between: %+v %v", o.r, o.err)
		}
		var full int
		s.db.DB.QueryRow(`SELECT COUNT(*) FROM auth_sessions WHERE user_id=? AND stage=?`, uid, StageFull).Scan(&full)
		if full != 0 {
			t.Fatalf("%d full sessions", full)
		}
	})
}

// Round 3, point 7: the old password is replaced before the link is made. A command that fails when it makes the link
// has still stopped the old password, and running it again makes the link.
func TestHostPasswordResetStopsTheOldPasswordBeforeTheLinkIsMade(t *testing.T) {
	s, pw, _ := setup(t)
	u, _ := s.UserByName("admin")
	storetest.Fail(t, s.db, func(q string) bool { return strings.Contains(q, "INSERT INTO invites") })
	if _, _, err := s.HostPasswordReset(u.ID); err == nil {
		t.Fatal("the reset worked although the link could not be made")
	}
	storetest.Heal(s.db)
	if _, _, err := s.Login("1.2.3.4", "admin", pw); err == nil {
		t.Fatal("the old password still works after a reset that failed at the link")
	}
	tok, _, err := s.HostPasswordReset(u.ID)
	if err != nil {
		t.Fatalf("the second run: %v", err)
	}
	if _, err := s.AcceptInvite(context.Background(), tok, "a-brand-new-password-1", nil); err != nil {
		t.Fatal(err)
	}
}
