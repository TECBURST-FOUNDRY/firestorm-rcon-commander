// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package auth

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/mfa"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"

	"golang.org/x/crypto/bcrypt"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
)

func setup(t *testing.T) (*Service, string, string) {
	dir := t.TempDir()
	st, err := storetest.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	s, created, err := NewWithOptions(st, dir, Options{Cost: bcrypt.MinCost})
	if err != nil || !created {
		t.Fatal(err, created)
	}
	s.Cost = bcrypt.MinCost
	b, err := os.ReadFile(s.InitialPath())
	if err != nil {
		t.Fatal(err)
	}
	return s, strings.TrimSpace(string(b)), dir
}

func TestInitialPasswordFile(t *testing.T) {
	t.Parallel()
	s, pw, _ := setup(t)
	fi, _ := os.Stat(s.InitialPath())
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode())
	}
	if len(pw) < 20 || !s.InitialPassword() {
		t.Fatal("password too short or not flagged initial")
	}
	if _, _, err := s.Login("c", "admin", pw); err != nil {
		t.Fatal(err)
	}
}

func TestLoginSessionLogout(t *testing.T) {
	t.Parallel()
	s, pw, _ := setup(t)
	if _, _, err := s.Login("c", "admin", "nope"); err != ErrInvalid {
		t.Fatal("wrong password accepted")
	}
	tok, _, err := s.Login("c", "admin", pw)
	if err != nil || !s.Valid(tok) || s.Valid("") || s.Valid("x") {
		t.Fatal("session")
	}
	s.Logout(tok)
	if s.Valid(tok) {
		t.Fatal("still valid after logout")
	}
}

func TestSessionExpiry(t *testing.T) {
	t.Parallel()
	s, pw, _ := setup(t)
	tok, _, _ := s.Login("c", "admin", pw)
	now := time.Now()
	s.Now = func() time.Time { return now.Add(SessionTTL + time.Hour) }
	if s.Valid(tok) {
		t.Fatal("expired session valid")
	}
}

func TestThrottle(t *testing.T) {
	t.Parallel()
	s, pw, _ := setup(t)
	for i := 0; i < s.MaxFails; i++ {
		if _, _, err := s.Login("1.2.3.4", "admin", "bad"); err != ErrInvalid {
			t.Fatal(err)
		}
	}
	if _, _, err := s.Login("1.2.3.4", "admin", pw); err != ErrThrottled {
		t.Fatal("right password must not pass while throttled")
	}
	// five failures also start the username backoff; a stranger's browser waits it out
	now := time.Now()
	s.Now = func() time.Time { return now.Add(s.BaseDelay) }
	if _, _, err := s.Login("5.6.7.8", "admin", pw); err != nil {
		t.Fatal("a few failures from one client must not lock the owner out elsewhere")
	}
	if _, err := s.CreateUser("other", "", "a-long-enough-pass"); err != nil {
		t.Fatal(err)
	}
	// the lock is per (username, client) pair: it cannot be used to lock out other accounts (I3)
	if _, _, err := s.Login("1.2.3.4", "other", "a-long-enough-pass"); err != nil {
		t.Fatal("another username from the same client is not locked")
	}
	s.Now = func() time.Time { return now.Add(s.Window + time.Second) }
	if _, _, err := s.Login("1.2.3.4", "admin", pw); err != nil {
		t.Fatal("throttle must expire")
	}
}

func TestChangePassword(t *testing.T) {
	t.Parallel()
	s, pw, _ := setup(t)
	tok, _, _ := s.Login("c", "admin", pw)
	other, _, _ := s.Login("c", "admin", pw)
	if _, err := s.ChangePassword(tok, pw, "short"); err != ErrWeak {
		t.Fatal(err)
	}
	if _, err := s.ChangePassword(tok, "wrong", "a-long-enough-pass"); err != ErrInvalid {
		t.Fatal(err)
	}
	if _, err := s.ChangePassword(tok, pw, "a-long-enough-pass"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(s.InitialPath()); !os.IsNotExist(err) {
		t.Fatal("initial file not removed")
	}
	if s.InitialPassword() || !s.Valid(tok) || s.Valid(other) {
		t.Fatal("flag/sessions after change")
	}
	if _, _, err := s.Login("c", "admin", pw); err != ErrInvalid {
		t.Fatal("old password still works")
	}
	if _, _, err := s.Login("c", "admin", "a-long-enough-pass"); err != nil {
		t.Fatal(err)
	}
}

func TestPasswordPersistsAcrossRestart(t *testing.T) {
	t.Parallel()
	s, pw, dir := setup(t)
	_ = s
	st, _ := storetest.Open(dir)
	defer st.Close()
	s2, created, _ := NewWithOptions(st, dir, Options{Cost: bcrypt.MinCost})
	if created {
		t.Fatal("must not regenerate")
	}
	s2.Cost = bcrypt.MinCost
	if _, _, err := s2.Login("c", "admin", pw); err != nil {
		t.Fatal(err)
	}
}

func TestWatchEndsOnExpiry(t *testing.T) {
	t.Parallel()
	s, pw, _ := setup(t)
	tok, _, err := s.Login("c", "admin", pw)
	if err != nil {
		t.Fatal(err)
	}
	// the session expires 2 s from now
	if _, err := s.db.DB.Exec(`UPDATE auth_sessions SET expires_at=?`, store.Time(time.Now().Add(2200*time.Millisecond))); err != nil {
		t.Fatal(err)
	}
	ctx, release, ok := s.Watch(context.Background(), tok)
	defer release()
	if !ok {
		t.Fatal("live session not watched")
	}
	select {
	case <-ctx.Done():
		t.Fatal("cancelled early")
	case <-time.After(300 * time.Millisecond):
	}
	select {
	case <-ctx.Done():
	case <-time.After(4 * time.Second):
		t.Fatal("watch outlived the session expiry")
	}
	if _, _, ok := s.Watch(context.Background(), "nope"); ok {
		t.Fatal("unknown token watched")
	}
}

func TestUsersSessionsDisabledAndRevoke(t *testing.T) {
	t.Parallel()
	s, pw, _ := setup(t)
	if _, err := s.CreateUser("Mod", "", "a-long-enough-pass"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateUser("mod", "", "a-long-enough-pass"); err != ErrUserTaken {
		t.Fatalf("usernames are case-insensitive unique: %v", err)
	}
	tok, u, err := s.Login("c", "MOD", "a-long-enough-pass") // case-insensitive login
	if err != nil || u.Username != "Mod" {
		t.Fatal(err, u)
	}
	if got, ok := s.UserOf(tok); !ok || got.ID != u.ID {
		t.Fatal("session belongs to the user")
	}
	if _, _, err := s.Login("c", "nobody", pw); err != ErrInvalid {
		t.Fatalf("unknown user: %v", err)
	}
	ctx, release, ok := s.Watch(context.Background(), tok)
	defer release()
	if !ok {
		t.Fatal("watch")
	}
	if err := s.SetDisabled(u.ID, true); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("disabling must end open streams")
	}
	if s.Valid(tok) {
		t.Fatal("session of a disabled user")
	}
	if _, _, err := s.Login("c2", "mod", "a-long-enough-pass"); err != ErrInvalid {
		t.Fatalf("disabled user logs in: %v", err)
	}
	s.SetDisabled(u.ID, false)
	tok2, _, err := s.Login("c3", "mod", "a-long-enough-pass")
	if err != nil {
		t.Fatal(err)
	}
	ctx2, rel2, _ := s.Watch(context.Background(), tok2)
	defer rel2()
	s.RevokeUsers(u.ID)
	select {
	case <-ctx2.Done():
	case <-time.After(time.Second):
		t.Fatal("RevokeUsers must cancel watchers")
	}
	if s.Valid(tok2) {
		t.Fatal("RevokeUsers must delete sessions")
	}
}

func TestChangePasswordOnlyOwnUserAndAdminFlag(t *testing.T) {
	t.Parallel()
	s, pw, _ := setup(t)
	s.CreateUser("mod", "", "a-long-enough-pass")
	mt, _, _ := s.Login("c", "mod", "a-long-enough-pass")
	if _, err := s.ChangePassword(mt, pw, "another-long-pass"); err != ErrInvalid {
		t.Fatalf("the admin's password must not work for mod: %v", err)
	}
	if _, err := s.ChangePassword(mt, "a-long-enough-pass", "another-long-pass"); err != nil {
		t.Fatal(err)
	}
	if !s.InitialPassword() {
		t.Fatal("another user's change must not clear the initial flag")
	}
}

func TestMigratedAdminKeepsPassword(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	st, _ := storetest.Open(dir)
	h, _ := bcrypt.GenerateFromPassword([]byte("old-admin-password"), bcrypt.MinCost)
	st.DB.Exec(`INSERT INTO users(id,username,display_name,password_hash,created_at) VALUES('u1','admin','admin',?,'2026-01-01T00:00:00Z')`, string(h))
	s, created, err := NewWithOptions(st, dir, Options{Cost: bcrypt.MinCost})
	if err != nil || created {
		t.Fatal(err, created)
	}
	s.Cost = bcrypt.MinCost
	if _, _, err := s.Login("c", "admin", "old-admin-password"); err != nil {
		t.Fatal(err)
	}
	st.Close()
}

// Review 2, F17: a login name the database cannot hold (NUL, invalid UTF-8) is an unknown name: the database is not
// asked (PostgreSQL would answer 22021 and the request 500), the answer and the work are those of a name that does
// not exist, and the attempt is counted against the client like one.
func TestLoginNameTheDatabaseCannotHoldIsAnUnknownName(t *testing.T) {
	t.Parallel()
	s, _, _ := setup(t)
	storetest.FailTable(t, s.db, "users") // a query for the name would fail: it must not be made
	for _, name := range []string{"adm\x00in", "adm\xffin"} {
		if _, _, err := s.Login("1.2.3.4", name, "bad"); err != ErrInvalid {
			t.Fatalf("%q: %v, want the answer for an unknown name", name, err)
		}
	}
	// counted like an unknown name: the failures of this client reach the limit
	for i := 0; i < s.MaxFails; i++ {
		s.Login("5.6.7.8", "ad\x00min", "bad")
	}
	if _, _, err := s.Login("5.6.7.8", "ad\x00min", "bad"); err != ErrThrottled {
		t.Fatalf("the attempts with such a name are not counted: %v", err)
	}
	if u, ok, err := s.UserByNameErr("adm\x00in"); ok || err != nil || u.ID != "" {
		t.Fatalf("UserByNameErr: %+v %v %v", u, ok, err)
	}
}

// Review 2, F10 (S12): the SetLocalLoginOffTx of the config apply ends the sessions of the local accounts in the same
// transaction, so that a failure after it cannot leave them alive.
func TestLocalLoginOffInATransactionEndsTheSessionsWithIt(t *testing.T) {
	t.Parallel()
	s, _, _ := setup(t)
	if _, err := s.CreateUser("other", "", "a-long-enough-pass"); err != nil {
		t.Fatal(err)
	}
	tok, _, err := s.Login("1.2.3.4", "other", "a-long-enough-pass")
	if err != nil || !s.Valid(tok) {
		t.Fatalf("%v", err)
	}
	tx, err := s.db.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetLocalLoginOffTx(tx, true); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	var n int
	s.db.DB.QueryRow(`SELECT COUNT(*) FROM auth_sessions WHERE user_id IN (SELECT id FROM users WHERE username='other')`).Scan(&n)
	if n != 0 {
		t.Fatalf("%d session(s) of a local account are left in the database after the switch", n)
	}
}

// Review 2, F10 (S4): an account of a deleted provider that is disabled already still has what is left ended: an
// earlier call may have failed after the flag.
func TestDisableProviderAccountsEndsWhatIsLeftOfADisabledAccount(t *testing.T) {
	t.Parallel()
	s, _, _ := setup(t)
	u, _, err := s.ProviderUser("idp", "sub-1", "P")
	if err != nil {
		t.Fatal(err)
	}
	tk, _, err := s.CreateToken("t", u.ID, "test", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.DB.Exec(`UPDATE users SET disabled=1 WHERE id=?`, u.ID); err != nil { // what an interrupted call left
		t.Fatal(err)
	}
	names, err := s.DisableProviderAccounts("idp")
	if err != nil || len(names) != 0 {
		t.Fatalf("names %v, %v: an account that was disabled is not newly disabled", names, err)
	}
	toks, _ := s.Tokens(u.ID, false)
	for _, x := range toks {
		if x.ID == tk.ID && x.RevokedAt.IsZero() {
			t.Fatal("the token of the disabled account of a deleted provider lives")
		}
	}
}

// Review 2, F10 (S12): a second-step check that could not read the database is not a wrong answer: Reauth gives the
// attempt back, so that an outage does not lock the person out.
func TestReauthGivesTheAttemptBackWhenTheDatabaseDoesNotAnswer(t *testing.T) {
	t.Parallel()
	s, _, _ := setup(t)
	now := fixedClock(s)
	uid, secret := victimWithTOTP(t, s)
	u, _ := s.UserByID(uid)
	sess, err := s.startSessionStage(u, s.mustHash(u.ID), SessionTTL, "password", StageFull)
	if err != nil {
		t.Fatal(err)
	}
	*now = now.Add(mfa.Period * time.Second)
	storetest.Fail(t, s.db, func(q string) bool { return strings.Contains(q, "SELECT secret_enc,last_step FROM totp") })
	for i := 0; i < s.MaxFails+3; i++ {
		if err := s.Reauth(context.Background(), sess.Token, "1.2.3.4", "totp", mfa.Code(secret, *now)); err == nil || !store.Unavailable(err) {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	storetest.Heal(s.db)
	if err := s.Reauth(context.Background(), sess.Token, "1.2.3.4", "totp", mfa.Code(secret, *now)); err != nil {
		t.Fatalf("the failures of an outage were counted against the person: %v", err)
	}
}

// Issue #91 (login 7): an account keeps at most MaxSessionsPerAccount sessions; a login beyond it ends the oldest,
// never the one just made.
func TestSessionsOfAnAccountAreCapped(t *testing.T) {
	t.Parallel()
	s, _, _ := setup(t)
	if _, err := s.CreateUser("other", "", "a-long-enough-pass"); err != nil {
		t.Fatal(err)
	}
	clock := time.Now()
	s.Now = func() time.Time { clock = clock.Add(3 * time.Second); return clock } // within the limit of logins per minute
	var toks []string
	for i := 0; i < MaxSessionsPerAccount+3; i++ {
		tok, _, err := s.Login("1.2.3.4", "other", "a-long-enough-pass")
		if err != nil {
			t.Fatal(i, err)
		}
		toks = append(toks, tok)
	}
	var n int
	s.db.DB.QueryRow(`SELECT COUNT(*) FROM auth_sessions WHERE user_id IN (SELECT id FROM users WHERE username='other')`).Scan(&n)
	if n != MaxSessionsPerAccount {
		t.Fatalf("%d sessions, want %d", n, MaxSessionsPerAccount)
	}
	for i, tok := range toks {
		if live := s.Valid(tok); live != (i >= 3) {
			t.Errorf("session %d: live=%v", i, live)
		}
	}
	// a login that knows only the password is another stage: however many there are, they end no full session
	u, _ := s.UserByName("other")
	hash := ""
	s.db.DB.QueryRow(`SELECT password_hash FROM users WHERE id=?`, u.ID).Scan(&hash)
	for i := 0; i < MaxSessionsPerAccount+3; i++ {
		clock = clock.Add(3 * time.Second)
		if _, err := s.startSessionChecked(u, hash, SessionTTL, "password", StageEnrol, needNothing); err != nil {
			t.Fatal(i, err)
		}
	}
	for i, tok := range toks[3:] {
		if !s.Valid(tok) {
			t.Errorf("full session %d ended by half logins", i+3)
		}
	}
}

// Issue #91 (login 7): at most MaxLoginsPerMinute sessions per account and minute, then the normal throttle answer. Only
// logins that proved the credentials count (wrong passwords never reach it, so a stranger cannot use it); it ends with the minute.
func TestSuccessfulLoginsPerAccountAreLimited(t *testing.T) {
	t.Parallel()
	s, _, _ := setup(t)
	if _, err := s.CreateUser("other", "", "a-long-enough-pass"); err != nil {
		t.Fatal(err)
	}
	clock := time.Now()
	s.Now = func() time.Time { return clock }
	for i := 0; i < MaxLoginsPerMinute; i++ {
		if _, _, err := s.Login("1.2.3.4", "other", "a-long-enough-pass"); err != nil {
			t.Fatal(i, err)
		}
	}
	r, err := s.LoginWith(context.Background(), "1.2.3.4", "other", "a-long-enough-pass", "")
	if !errors.Is(err, ErrThrottled) || r.RetryAfter <= 0 || r.Token != "" {
		t.Fatalf("login %d within a minute: %v %+v", MaxLoginsPerMinute+1, err, r)
	}
	clock = clock.Add(61 * time.Second)
	if _, _, err := s.Login("1.2.3.4", "other", "a-long-enough-pass"); err != nil {
		t.Fatalf("a minute later: %v", err)
	}
}
