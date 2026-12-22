// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package auth

import (
	"context"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/mfa"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
)

// changeHeldAfterRead starts a password change of the account, holds it after it read the stored hash, runs
// between, and returns what the change ended with.
func changeHeldAfterRead(t *testing.T, s *Service, session, current, next string, between func()) (device string, revoked int, err error) {
	t.Helper()
	hit, release := storetest.PauseAfter(t, func(q string) bool { return strings.Contains(q, "SELECT password_hash FROM users WHERE id=?") })
	type out struct {
		device  string
		revoked int
		err     error
	}
	done := make(chan out, 1)
	go func() {
		d, n, err := s.ChangePasswordCounted(session, current, next)
		done <- out{d, n, err}
	}()
	<-hit
	between()
	release()
	o := <-done
	return o.device, o.revoked, o.err
}

// Round 2, point 3: a password change that read the hash and lost the race to a reset link changes nothing.
func TestPasswordChangeRunningWhileAResetLinkIsAcceptedLoses(t *testing.T) {
	s, pw, _ := setup(t)
	u, _ := s.UserByName("admin")
	res, _, err := s.Login("1.2.3.4", "admin", pw)
	if err != nil {
		t.Fatal(err)
	}
	session := res
	var viaLink string
	device, n, err := changeHeldAfterRead(t, s, session, pw, "the-changed-one-1", func() {
		tok, _, err := s.CreateInvite(u.ID, User{Username: "someone"})
		if err != nil {
			t.Error(err)
			return
		}
		viaLink = "the-reset-one-12345"
		if _, err := s.AcceptInvite(context.Background(), tok, viaLink, nil); err != nil {
			t.Error(err)
		}
	})
	if err != ErrInvalid || device != "" || n != 0 {
		t.Fatalf("the change that lost: %q %d %v", device, n, err)
	}
	if _, _, err := s.Login("1.2.3.4", "admin", viaLink); err != nil {
		t.Fatalf("the reset password does not work: %v", err)
	}
	if _, _, err := s.Login("1.2.3.4", "admin", "the-changed-one-1"); err == nil {
		t.Fatal("the lost change took effect")
	}
}

// Round 2, point 3: a lost change ends no session, no token, and makes no device token.
func TestLostPasswordChangeEndsNothing(t *testing.T) {
	s, pw, _ := setup(t)
	u, _ := s.UserByName("admin")
	mine, _, err := s.Login("1.2.3.4", "admin", pw)
	if err != nil {
		t.Fatal(err)
	}
	other, _, err := s.Login("5.6.7.8", "admin", pw)
	if err != nil {
		t.Fatal(err)
	}
	tk, _, err := s.CreateToken("t", u.ID, u.Username, 0)
	if err != nil {
		t.Fatal(err)
	}
	device, n, err := changeHeldAfterRead(t, s, mine, pw, "the-changed-one-1", func() {
		if _, err := s.db.DB.Exec(`UPDATE users SET password_hash=? WHERE id=?`, "$2a$04$changedchangedchangedchangeuQ3d3pOe7n3sYFfM2yDrQ3QwG9U1S", u.ID); err != nil {
			t.Error(err)
		}
	})
	if err != ErrInvalid || device != "" || n != 0 {
		t.Fatalf("lost change: %q %d %v", device, n, err)
	}
	if !s.Valid(other) || !s.Valid(mine) {
		t.Fatal("a session was ended by a change that did not happen")
	}
	if got, ok, _ := s.TokenByID(tk.ID); !ok || !got.RevokedAt.IsZero() {
		t.Fatal("an API token was revoked by a change that did not happen")
	}
}

// Round 2, point 4: the host's reset ends the old password at once: it never works again, the link sets a new one,
// and the account is still an account that can log in (the last-administrator checks count it).
func TestHostPasswordResetStopsTheOldPasswordAtOnce(t *testing.T) {
	s, pw, _ := setup(t) // the sole owner and the break-glass account: "admin"
	u, _ := s.UserByName("admin")
	before, _ := s.passwordHash(u.ID)
	tok, _, err := s.HostPasswordReset(u.ID)
	if err != nil {
		t.Fatal(err)
	}
	after, _ := s.passwordHash(u.ID)
	if after == "" || after == before {
		t.Fatalf("the hash after the reset: %q", after)
	}
	if _, _, err := s.Login("1.2.3.4", "admin", pw); err != ErrInvalid {
		t.Fatalf("the old password after the reset: %v", err)
	}
	if !s.CanLogIn(u.ID) {
		t.Fatal("the account counts as one that cannot log in")
	}
	res, err := s.AcceptInvite(context.Background(), tok, "a-brand-new-password-1", nil)
	if err != nil || res.Token == "" {
		t.Fatalf("the link: %+v %v", res, err)
	}
	if _, _, err := s.Login("1.2.3.4", "admin", "a-brand-new-password-1"); err != nil {
		t.Fatal(err)
	}
	// the command can be run again when the link is lost: the new link works, the first one does not
	tok2, _, err := s.HostPasswordReset(u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Login("1.2.3.4", "admin", "a-brand-new-password-1"); err != ErrInvalid {
		t.Fatalf("the password before the second reset: %v", err)
	}
	if _, err := s.AcceptInvite(context.Background(), tok2, "another-new-password-2", nil); err != nil {
		t.Fatal(err)
	}
}

// Round 2, point 4: the replacement hash is a real bcrypt hash that nobody knows, not the empty one that reads as
// "an account without a password".
func TestHostPasswordResetKeepsTheAccountAPasswordAccount(t *testing.T) {
	s, _, _ := setup(t)
	u, _ := s.UserByName("admin")
	if _, _, err := s.HostPasswordReset(u.ID); err != nil {
		t.Fatal(err)
	}
	h, _ := s.passwordHash(u.ID)
	if _, err := bcrypt.Cost([]byte(h)); err != nil {
		t.Fatalf("not a bcrypt hash: %q", h)
	}
	if ok, _ := s.CanLogInErr(u.ID); !ok {
		t.Fatal("cannot log in")
	}
}

// Round 2, point 5: the recovery commands remove the bindings of the tokens they end, in the revocation's own
// transaction.
func TestRevokingTokensRemovesTheirBindings(t *testing.T) {
	s, _, _ := setup(t)
	u, _ := s.UserByName("admin")
	tk, _, err := s.CreateToken("ci", u.ID, u.Username, 0)
	if err != nil {
		t.Fatal(err)
	}
	keep, _, _ := s.CreateToken("other", "someone-else", "x", 0)
	bind := func(id string) {
		if _, err := s.db.DB.Exec(`INSERT INTO bindings(role_id,subject,scope_kind,scope_values,created_at) VALUES('moderator',?,'all','[]','2026-01-01T00:00:00Z')`, "token:"+id); err != nil {
			t.Fatal(err)
		}
	}
	bind(tk.ID)
	bind(keep.ID)
	count := func(id string) (n int) {
		s.db.DB.QueryRow(`SELECT COUNT(*) FROM bindings WHERE subject=?`, "token:"+id).Scan(&n)
		return
	}
	if _, _, err := s.HostPasswordReset(u.ID); err != nil {
		t.Fatal(err)
	}
	if count(tk.ID) != 0 {
		t.Fatal("the binding of the ended token is still there")
	}
	if count(keep.ID) != 1 {
		t.Fatal("the binding of another account's token was removed")
	}
	tk2, _, _ := s.CreateToken("ci2", u.ID, u.Username, 0)
	bind(tk2.ID)
	if err := s.ResetTwoFactor(u.ID); err != nil {
		t.Fatal(err)
	}
	if count(tk2.ID) != 0 {
		t.Fatal("the two-factor reset left the binding of the ended token")
	}
}

// Round 2, point 9: the second step opens a session only while the factor that answered still exists; a two-factor
// reset between the answer and the session ends the login.
func TestSecondStepAfterATwoFactorResetOpensNoSession(t *testing.T) {
	s, pw, _ := setup(t)
	now := fixedClock(s)
	uid, secret := withTOTP(t, s)
	*now = now.Add(mfa.Period * time.Second)
	r, err := s.LoginWith(context.Background(), "1.2.3.4", "admin", pw, "")
	if err != nil || r.Pending == "" {
		t.Fatalf("%+v %v", r, err)
	}
	st, _, err := s.BeginStep2(r.Pending, "1.2.3.4")
	if err != nil {
		t.Fatal(err)
	}
	if !one(st.CheckTOTP(mfa.Code(secret, s.Now()))) {
		t.Fatal("the code was refused")
	}
	if err := s.ResetTwoFactor(uid); err != nil { // an administrator or the command line, in between
		t.Fatal(err)
	}
	if res, err := st.Done("password+totp"); err != ErrInvalid || res.Token != "" {
		t.Fatalf("the second step after the reset: %+v %v", res, err)
	}
	if n := sessionsOf(s, uid); n != 0 {
		t.Fatalf("%d sessions", n)
	}
}

func sessionsOf(s *Service, uid string) (n int) {
	s.db.DB.QueryRow(`SELECT COUNT(*) FROM auth_sessions WHERE user_id=?`, uid).Scan(&n)
	return
}

// Round 2, point 9: nor does a passkey login that was running while the passkeys were reset.
func TestPasskeyLoginRunningDuringATwoFactorResetOpensNoSession(t *testing.T) {
	s, _, _ := setup(t)
	u, _ := s.UserByName("admin")
	if _, err := s.AddPasskey(u.ID, "key", "cred-1", "{}"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetPasskeyLogin(u.ID, true); err != nil {
		t.Fatal(err)
	}
	hit, release := storetest.PauseAfter(t, func(q string) bool { return strings.Contains(q, "SELECT password_hash FROM users WHERE id=?") })
	type out struct {
		r   LoginResult
		err error
	}
	done := make(chan out, 1)
	go func() {
		r, err := s.PasskeySession(u.ID)
		done <- out{r, err}
	}()
	<-hit
	if err := s.ResetTwoFactor(u.ID); err != nil {
		t.Error(err)
	}
	release()
	o := <-done
	if o.err != ErrInvalid || o.r.Token != "" || sessionsOf(s, u.ID) != 0 {
		t.Fatalf("the passkey login after the reset: %+v %v", o.r, o.err)
	}
	// without the reset it works
	s.AddPasskey(u.ID, "key", "cred-2", "{}")
	s.SetPasskeyLogin(u.ID, true)
	if r, err := s.PasskeySession(u.ID); err != nil || r.Token == "" {
		t.Fatalf("a passkey login with a passkey: %+v %v", r, err)
	}
}

// Round 2, point 9: an API token is made only while the password hash of the account that asked is the one the
// request began with; a password change in between (whose token revocation may already have run) leaves no token.
func TestTokenIsNotMadeAfterThePasswordChanged(t *testing.T) {
	s, pw, _ := setup(t)
	u, _ := s.UserByName("admin")
	session, _, err := s.Login("1.2.3.4", "admin", pw)
	if err != nil {
		t.Fatal(err)
	}
	hash := s.mustHash(u.ID)
	hit, release := storetest.PauseAfter(t, func(q string) bool { return strings.Contains(q, "FROM api_tokens WHERE owner_id=?") })
	type out struct {
		tk  Token
		err error
	}
	done := make(chan out, 1)
	go func() {
		tk, _, err := s.CreateTokenWhile("ci", u.ID, u.ID, 0, session, hash)
		done <- out{tk, err}
	}()
	<-hit
	if _, _, err := s.ChangePasswordCounted(session, pw, "the-changed-one-1"); err != nil {
		t.Error(err)
	}
	release()
	o := <-done
	if o.err != ErrInvalid {
		t.Fatalf("the token that began before the change: %+v %v", o.tk, o.err)
	}
	var n int
	s.db.DB.QueryRow(`SELECT COUNT(*) FROM api_tokens WHERE owner_id=?`, u.ID).Scan(&n)
	if n != 0 {
		t.Fatalf("%d tokens", n)
	}
	// with the current hash it works
	if _, _, err := s.CreateTokenWhile("ci", u.ID, u.ID, 0, session, s.mustHash(u.ID)); err != nil {
		t.Fatal(err)
	}
}

// Round 2, point 9: a request whose session was ended by a password change from another session makes no token,
// even when it read the new hash only after the change (its token revocation may have run already).
func TestTokenIsNotMadeByASessionTheChangeEnded(t *testing.T) {
	s, pw, _ := setup(t)
	u, _ := s.UserByName("admin")
	stolen, _, err := s.Login("1.2.3.4", "admin", pw)
	if err != nil {
		t.Fatal(err)
	}
	owner, _, err := s.Login("5.6.7.8", "admin", pw)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.ChangePasswordCounted(owner, pw, "the-changed-one-1"); err != nil {
		t.Fatal(err)
	}
	// the hash is read after the change: it matches, the session does not
	if _, _, err := s.CreateTokenWhile("ci", u.ID, u.ID, 0, stolen, s.mustHash(u.ID)); err != ErrInvalid {
		t.Fatalf("the ended session made a token: %v", err)
	}
	var n int
	s.db.DB.QueryRow(`SELECT COUNT(*) FROM api_tokens WHERE owner_id=?`, u.ID).Scan(&n)
	if n != 0 {
		t.Fatalf("%d tokens", n)
	}
	if _, _, err := s.CreateTokenWhile("ci", u.ID, u.ID, 0, owner, s.mustHash(u.ID)); err != nil {
		t.Fatalf("the session of the change: %v", err)
	}
}
