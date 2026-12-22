// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package auth

import (
	"bytes"
	"context"
	"encoding/base32"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/mfa"
)

// withTOTP enrols and confirms a TOTP for the admin and returns its secret.
func withTOTP(t *testing.T, s *Service) (uid string, secret []byte) {
	t.Helper()
	u, _ := s.UserByName("admin")
	b32, uri, err := s.BeginTOTP(u.ID, "admin", "RCON Commander")
	if err != nil || uri == "" {
		t.Fatal(err)
	}
	secret, err = base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(b32)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ConfirmTOTP(u.ID, "000000"); err != ErrBadCode && mfa.Code(secret, s.Now()) != "000000" {
		t.Fatalf("a wrong code confirmed the enrolment: %v", err)
	}
	if err := s.ConfirmTOTP(u.ID, mfa.Code(secret, s.Now())); err != nil {
		t.Fatal(err)
	}
	return u.ID, secret
}

func fixedClock(s *Service) *time.Time {
	now := time.Unix(1_800_000_000, 0)
	s.Now = func() time.Time { return now }
	return &now
}

func TestPasswordAloneOpensNothingWithATotp(t *testing.T) {
	t.Parallel()
	s, pw, _ := setup(t)
	now := fixedClock(s)
	uid, secret := withTOTP(t, s)
	*now = now.Add(mfa.Period * time.Second) // the step of the enrolment code is used up
	r, err := s.LoginWith(context.Background(), "1.2.3.4", "admin", pw, "")
	if err != nil || r.Token != "" || r.Device != "" || r.Pending == "" {
		t.Fatalf("a password with a second factor enrolled gave %+v %v", r, err)
	}
	var last string
	s.db.DB.QueryRow(`SELECT last_login_at FROM users WHERE id=?`, uid).Scan(&last)
	if last != "" {
		t.Error("the login time was written before the second step")
	}
	st, _, err := s.BeginStep2(r.Pending, "1.2.3.4")
	if err != nil {
		t.Fatal(err)
	}
	if one(st.CheckTOTP("123456")) && mfa.Code(secret, s.Now()) != "123456" {
		t.Fatal("wrong code accepted")
	}
	st.Fail()
	st, _, err = s.BeginStep2(r.Pending, "1.2.3.4")
	if err != nil || !one(st.CheckTOTP(mfa.Code(secret, s.Now()))) {
		t.Fatal(err)
	}
	res, err := st.Done("password+totp")
	if err != nil || !s.Valid(res.Token) || res.Device == "" {
		t.Fatalf("%+v %v", res, err)
	}
	// the ticket is spent
	if _, _, err := s.BeginStep2(r.Pending, "1.2.3.4"); err != ErrNoTicket {
		t.Errorf("a spent ticket: %v", err)
	}
}

func TestDeviceTokenDoesNotSkipTheSecondFactor(t *testing.T) {
	t.Parallel()
	s, pw, _ := setup(t)
	fixedClock(s)
	first, err := s.LoginWith(context.Background(), "1.2.3.4", "admin", pw, "")
	if err != nil || first.Device == "" {
		t.Fatal(err)
	}
	withTOTP(t, s)
	r, err := s.LoginWith(context.Background(), "1.2.3.4", "admin", pw, first.Device)
	if err != nil || r.Token != "" || r.Pending == "" {
		t.Fatalf("a trusted browser skipped the second factor: %+v %v", r, err)
	}
}

func TestTOTPCodeWorksOnceEvenInParallel(t *testing.T) {
	t.Parallel()
	s, _, _ := setup(t)
	fixedClock(s)
	uid, secret := withTOTP(t, s)
	s.Now = func() time.Time { return time.Unix(1_800_000_000, 0).Add(2 * mfa.Period * time.Second) } // a later step than the enrolment
	code := mfa.Code(secret, s.Now())
	var ok atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if one(s.checkTOTP(uid, code)) {
				ok.Add(1)
			}
		}()
	}
	wg.Wait()
	if ok.Load() != 1 {
		t.Fatalf("%d parallel uses of one code succeeded", ok.Load())
	}
	// an older step after a newer one
	if one(s.checkTOTP(uid, mfa.Code(secret, s.Now().Add(-mfa.Period*time.Second)))) {
		t.Error("an older step was accepted after a newer one")
	}
}

func TestRecoveryCodeWorksOnce(t *testing.T) {
	t.Parallel()
	s, _, _ := setup(t)
	uid, _ := withTOTP(t, s)
	codes, err := s.NewRecoveryCodes(uid)
	if err != nil || len(codes) != 10 || one(s.FactorsOf(uid)).Recovery != 10 {
		t.Fatal(err)
	}
	var ok atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if one(s.useRecovery(uid, codes[3])) {
				ok.Add(1)
			}
		}()
	}
	wg.Wait()
	if ok.Load() != 1 || one(s.FactorsOf(uid)).Recovery != 9 {
		t.Fatalf("a recovery code worked %d times", ok.Load())
	}
	if one(s.useRecovery(uid, "aaaa-bbbb-cccc")) {
		t.Error("a made-up code")
	}
	// new codes replace the old set
	if _, err := s.NewRecoveryCodes(uid); err != nil || one(s.useRecovery(uid, codes[0])) {
		t.Error("an old code works after regeneration")
	}
	var stored int
	s.db.DB.QueryRow(`SELECT COUNT(*) FROM recovery_codes WHERE code_hash LIKE '%' || ? || '%'`, codes[0][:4]).Scan(&stored)
	if stored != 0 {
		t.Error("a code is stored in plain")
	}
}

func TestSecondStepIsThrottledAndTicketsAreBound(t *testing.T) {
	t.Parallel()
	s, pw, _ := setup(t)
	now := fixedClock(s)
	withTOTP(t, s)
	login := func(client string) string {
		r, err := s.LoginWith(context.Background(), client, "admin", pw, "")
		if err != nil || r.Pending == "" {
			t.Fatalf("%v %+v", err, r)
		}
		return r.Pending
	}
	tk := login("9.9.9.9")
	if _, _, err := s.BeginStep2(tk, "8.8.8.8"); err != ErrNoTicket {
		t.Errorf("a ticket works from another client: %v", err)
	}
	if _, ok := s.PendingUser(tk, "9.9.9.9"); !ok {
		t.Fatal("pending user")
	}
	locked := false
	for i := 0; i < 5; i++ {
		st, _, err := s.BeginStep2(tk, "9.9.9.9")
		if err != nil {
			if err == ErrNoTicket { // the fifth failure spent the ticket
				break
			}
			t.Fatal(i, err)
		}
		if one(st.CheckTOTP("111111")) {
			t.Skip("the guess was right")
		}
		for _, l := range st.Fail() {
			locked = locked || l.Kind == "pair"
		}
	}
	if !locked {
		t.Error("five wrong codes did not lock the (username, client) pair")
	}
	if _, _, err := s.BeginStep2(tk, "9.9.9.9"); err != ErrNoTicket {
		t.Errorf("the ticket survived five failures: %v", err)
	}
	// a fresh ticket from the same client is refused by the pair lock, whatever the device cookie says
	tk2 := login("9.9.9.9")
	if _, _, err := s.BeginStep2(tk2, "9.9.9.9"); err != ErrThrottled {
		t.Errorf("a fresh ticket of a locked pair: %v", err)
	}
	// the window ends
	*now = now.Add(11 * time.Minute)
	tk3 := login("9.9.9.9")
	if _, _, err := s.BeginStep2(tk3, "9.9.9.9"); err != nil {
		t.Errorf("after the window: %v", err)
	}
	// a ticket expires after five minutes
	tk4 := login("7.7.7.7")
	*now = now.Add(PendingTTL + time.Second)
	if _, _, err := s.BeginStep2(tk4, "7.7.7.7"); err != ErrNoTicket {
		t.Errorf("an expired ticket: %v", err)
	}
}

func TestEnrolOnlySessionAndPromotion(t *testing.T) {
	t.Parallel()
	s, pw, _ := setup(t)
	fixedClock(s)
	s.TwoFactorRequired = func(string) (bool, error) { return true, nil }
	r, err := s.LoginWith(context.Background(), "1.1.1.1", "admin", pw, "")
	if err != nil || r.Token == "" || r.Stage != StageEnrol || r.Device != "" {
		t.Fatalf("%+v %v", r, err)
	}
	if i, _ := s.SessionOf(r.Token); i.Stage != StageEnrol {
		t.Fatal("the stage is not stored")
	}
	if _, err := s.Promote(r.Token); err == nil {
		t.Fatal("promoted without a second factor")
	}
	uid, _ := withTOTP(t, s)
	full, err := s.Promote(r.Token)
	if err != nil || full.Token == r.Token || s.Valid(r.Token) || !s.Valid(full.Token) {
		t.Fatalf("%+v %v", full, err)
	}
	if i, _ := s.SessionOf(full.Token); i.Stage != StageFull || !s.Fresh(full.Token) {
		t.Fatalf("%+v", i)
	}
	_ = uid
}

func TestResetTwoFactorEndsSessions(t *testing.T) {
	t.Parallel()
	s, pw, _ := setup(t)
	tok, _, _ := s.Login("c", "admin", pw)
	uid, _ := withTOTP(t, s)
	if err := s.ResetTwoFactor(uid); err != nil || s.HasSecondFactor(uid) || s.Valid(tok) {
		t.Fatal("reset", err)
	}
}

func TestReauthMakesTheSessionFresh(t *testing.T) {
	t.Parallel()
	s, pw, _ := setup(t)
	now := fixedClock(s)
	tok, _, _ := s.Login("c", "admin", pw)
	*now = now.Add(FreshTTL + time.Minute)
	if s.Fresh(tok) {
		t.Fatal("still fresh")
	}
	if err := s.Reauth(context.Background(), tok, "c", "password", "wrong password"); err != ErrBadCode {
		t.Fatal(err)
	}
	if err := s.Reauth(context.Background(), tok, "c", "password", pw); err != nil || !s.Fresh(tok) {
		t.Fatal(err)
	}
	uid, secret := withTOTP(t, s)
	*now = now.Add(FreshTTL + time.Minute)
	if err := s.Reauth(context.Background(), tok, "c", "password", pw); err != ErrNoFactor {
		t.Errorf("a password counts as fresh with a second factor enrolled: %v", err)
	}
	*now = now.Add(time.Minute)
	if err := s.Reauth(context.Background(), tok, "c", "totp", mfa.Code(secret, s.Now())); err != nil || !s.Fresh(tok) {
		t.Fatal(err)
	}
	_ = uid
}

func TestOneClientCannotPushOutOthersTickets(t *testing.T) {
	t.Parallel()
	s, pw, _ := setup(t)
	fixedClock(s)
	withTOTP(t, s)
	s.MaxFails, s.ClientMaxFails = 1000, 1000 // the password step is not what is tested here
	victim, err := s.LoginWith(context.Background(), "5.5.5.5", "admin", pw, "")
	if err != nil || victim.Pending == "" {
		t.Fatal(err)
	}
	var first string
	for i := 0; i < MaxPendingPerClient+10; i++ {
		r, err := s.LoginWith(context.Background(), "6.6.6.6", "admin", pw, "")
		if err != nil || r.Pending == "" {
			t.Fatal(i, err)
		}
		if i == 0 {
			first = r.Pending
		}
	}
	if _, ok := s.PendingUser(first, "6.6.6.6"); ok {
		t.Error("a client holds more tickets than its quota")
	}
	if _, ok := s.PendingUser(victim.Pending, "5.5.5.5"); !ok {
		t.Error("another client's ticket was evicted by a flood")
	}
}

func TestRecoveryKeyIsASubkeyNotTheBoxKey(t *testing.T) {
	t.Parallel()
	s, _, dir := setup(t)
	raw, err := os.ReadFile(filepath.Join(dir, MFAKeyFile))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(s.mfaKey, raw) || bytes.Contains(s.mfaKey, raw[:16]) {
		t.Error("the recovery-code key is the AES key")
	}
}

func TestTokensStopWithTheirOwnersAbilityToLogIn(t *testing.T) {
	t.Parallel()
	s, pw, _ := setup(t)
	u, _ := s.CreateUser("bob", "", pw)
	_, secret, err := s.CreateToken("t", u.ID, u.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.TokenOf(secret); !ok {
		t.Fatal("a fresh token")
	}
	var revoked []string
	s.OnTokensRevoked = func(ids []string) { revoked = append(revoked, ids...) }
	// local login off: the owner cannot log in, so the token does not work (it is not revoked: it works again with login)
	s.SetLocalLoginOff(true)
	if _, ok, _ := s.TokenOf(secret); ok {
		t.Error("a token works while its owner's local login is off")
	}
	s.SetLocalLoginOff(false)
	if _, ok, _ := s.TokenOf(secret); !ok {
		t.Error("the token did not come back with local login")
	}
	// a role that requires two-factor and an owner without one
	s.TwoFactorRequired = func(string) (bool, error) { return true, nil }
	if _, ok, _ := s.TokenOf(secret); ok {
		t.Error("a token works for an owner who must enrol")
	}
	s.TwoFactorRequired = nil
	// disabling revokes for good, enabling does not bring it back; the bindings are told to go
	s.SetDisabled(u.ID, true)
	s.SetDisabled(u.ID, false)
	if _, ok, _ := s.TokenOf(secret); ok || len(revoked) != 1 {
		t.Errorf("token after disable and enable: revoked %v", revoked)
	}
	_, secret2, _ := s.CreateToken("t2", u.ID, u.ID, 0)
	s.DeleteUser(u.ID)
	if _, ok, _ := s.TokenOf(secret2); ok || len(revoked) != 2 {
		t.Errorf("token of a deleted owner: %v", revoked)
	}
}
