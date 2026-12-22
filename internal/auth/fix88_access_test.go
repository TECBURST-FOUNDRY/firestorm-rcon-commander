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

// mustHash is the stored password hash of an account (tests that open a session by hand pass the real one, as a
// login does).
func (s *Service) mustHash(id string) string {
	h, err := s.passwordHash(id)
	if err != nil {
		panic(err)
	}
	return h
}

// loginHeldAfterRead starts a login, holds it after the first query that contains query has run, runs change, and
// returns what the login ended with.
func loginHeldAfterRead(t *testing.T, s *Service, pw, query string, change func()) (LoginResult, error) {
	t.Helper()
	hit, release := storetest.PauseAfter(t, func(q string) bool { return strings.Contains(q, query) })
	type out struct {
		r   LoginResult
		err error
	}
	done := make(chan out, 1)
	go func() {
		r, err := s.LoginWith(context.Background(), "1.2.3.4", "admin", pw, "")
		done <- out{r, err}
	}()
	<-hit
	change()
	release()
	o := <-done
	return o.r, o.err
}

// Item 1: a login that read the account before its password changed opens no session.
func TestLoginRunningDuringAPasswordChangeOpensNoSession(t *testing.T) {
	s, pw, _ := setup(t)
	u, _ := s.UserByName("admin")
	other, _, err := s.Login("5.6.7.8", "admin", pw)
	if err != nil {
		t.Fatal(err)
	}
	r, err := loginHeldAfterRead(t, s, pw, "password_hash FROM users WHERE username=?", func() {
		if _, err := s.ChangePassword(other, pw, "another-long-password-1"); err != nil {
			t.Error(err)
		}
	})
	if err != ErrInvalid || r.Token != "" || s.Valid(r.Token) {
		t.Fatalf("the login that began before the change got %+v %v", r, err)
	}
	var n int
	s.db.DB.QueryRow(`SELECT COUNT(*) FROM auth_sessions WHERE user_id=?`, u.ID).Scan(&n)
	if n != 1 { // the one that changed the password
		t.Fatalf("%d sessions of the account after the change", n)
	}
	// a login with the new password is fine
	if _, _, err := s.Login("1.2.3.4", "admin", "another-long-password-1"); err != nil {
		t.Fatal(err)
	}
}

// Item 1: nor does one that began before a second factor was switched on.
func TestLoginRunningDuringTwoFactorEnrolmentOpensNoSession(t *testing.T) {
	s, pw, _ := setup(t)
	fixedClock(s)
	var uid string
	r, err := loginHeldAfterRead(t, s, pw, "SELECT confirmed FROM totp", func() { uid, _ = withTOTP(t, s) })
	if err != ErrInvalid || r.Token != "" {
		t.Fatalf("a password-only login that began before the second factor got %+v %v", r, err)
	}
	var n int
	s.db.DB.QueryRow(`SELECT COUNT(*) FROM auth_sessions WHERE user_id=?`, uid).Scan(&n)
	if n != 0 {
		t.Fatalf("%d sessions", n)
	}
}

// Item 1: the ticket of the second step keeps the hash of the first: a password changed between the two ends the login.
func TestSecondStepAfterAPasswordChangeOpensNoSession(t *testing.T) {
	s, pw, _ := setup(t)
	now := fixedClock(s)
	uid, secret := withTOTP(t, s)
	*now = now.Add(mfa.Period * time.Second)
	r, err := s.LoginWith(context.Background(), "1.2.3.4", "admin", pw, "")
	if err != nil || r.Pending == "" {
		t.Fatalf("%+v %v", r, err)
	}
	if _, err := s.db.DB.Exec(`UPDATE users SET password_hash=? WHERE id=?`, "$2a$04$changedchangedchangedchangeuQ3d3pOe7n3sYFfM2yDrQ3QwG9U1S", uid); err != nil {
		t.Fatal(err)
	}
	st, _, err := s.BeginStep2(r.Pending, "1.2.3.4")
	if err != nil {
		t.Fatal(err)
	}
	if !one(st.CheckTOTP(mfa.Code(secret, s.Now()))) {
		t.Fatal("the code was refused")
	}
	if res, err := st.Done("password+totp"); err != ErrInvalid || res.Token != "" {
		t.Fatalf("the second step after the password changed: %+v %v", res, err)
	}
}
