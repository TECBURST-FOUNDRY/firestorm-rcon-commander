// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package auth

import (
	"context"
	"encoding/base32"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/mfa"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store/storetest"
	"golang.org/x/crypto/bcrypt"
)

// Second review of PR #54, minor 2: the cap counts per account in an exact table, so accounts never share a count.

func r2UserWithTOTP(t *testing.T, s *Service, name string) (uid string, secret []byte) {
	t.Helper()
	u, err := s.CreateUser(name, "", "victim-password-123")
	if err != nil {
		t.Fatal(err)
	}
	b32, _, err := s.BeginTOTP(u.ID, name, "RCON Commander")
	if err != nil {
		t.Fatal(err)
	}
	secret, _ = base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(b32)
	if err := s.ConfirmTOTP(u.ID, mfa.Code(secret, s.Now())); err != nil {
		t.Fatal(err)
	}
	return u.ID, secret
}

func TestR2OtherAccountsNeverSeeOrResetACount(t *testing.T) {
	t.Parallel()
	s, _, _ := setup(t)
	now := fixedClock(s)
	s.useSlotCount(1) // every hashed table collapses to one slot; the cap must not
	victim, _ := r2UserWithTOTP(t, s, "victim")
	attacker, _ := r2UserWithTOTP(t, s, "mallory")
	for i := 0; i < SecondFactorCap; i++ {
		s.noteSecondFailure(victim)
	}
	if _, locked := s.SecondLock(victim); !locked {
		t.Fatal("victim not locked")
	}
	if _, seen := s.SecondLock(attacker); seen {
		t.Error("another account's lock shows on the attacker's own page")
	}
	// re-enrolling the attacker's own TOTP clears nothing of the victim's
	if err := s.RemoveTOTP(attacker); err != nil {
		t.Fatal(err)
	}
	b32, _, err := s.BeginTOTP(attacker, "mallory", "x")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(b32)
	if err := s.ConfirmTOTP(attacker, mfa.Code(raw, *now)); err != nil {
		t.Fatal(err)
	}
	if _, still := s.SecondLock(victim); !still {
		t.Error("confirming a TOTP on another account cleared the victim's count")
	}
}

func TestR2AnotherAccountsFailuresDoNotLockTheVictim(t *testing.T) {
	t.Parallel()
	s, _, _ := setup(t)
	fixedClock(s)
	s.useSlotCount(1)
	victim, _ := r2UserWithTOTP(t, s, "victim")
	attacker, _ := r2UserWithTOTP(t, s, "mallory")
	for i := 0; i < SecondFactorCap; i++ {
		s.noteSecondFailure(attacker)
	}
	if _, locked := s.SecondLock(victim); locked {
		t.Error("the attacker's own wrong answers locked the victim")
	}
	if _, locked := s.SecondLock(attacker); !locked {
		t.Error("the attacker's own cap does not hold")
	}
}

func TestR2OneWrongGuessPerDayKeepsTheTableSmall(t *testing.T) {
	t.Parallel()
	s, _, _ := setup(t)
	now := fixedClock(s)
	for i := 0; i < 50; i++ {
		s.noteSecondFailure(fmt.Sprintf("u_%d", i))
	}
	if n := s.secondEntries(); n != 50 {
		t.Fatalf("%d entries for 50 accounts", n)
	}
	*now = now.Add(SecondFactorWindow + time.Hour)
	s.noteSecondFailure("u_fresh") // any use drops the entries whose window ended
	if n := s.secondEntries(); n != 1 {
		t.Fatalf("%d entries after every window ended", n)
	}
}

// Minor 1: check and count are one step, so parallel answers cannot pass the cap together.
func TestR2ParallelAnswersCannotOvershootTheCap(t *testing.T) {
	t.Parallel()
	s, _, _ := setup(t)
	now := fixedClock(s)
	uid, secret := r2UserWithTOTP(t, s, "victim")
	for i := 0; i < SecondFactorCap-1; i++ {
		s.noteSecondFailure(uid)
	}
	*now = now.Add(11 * time.Minute) // the username pacing window is over
	var steps []*Step2
	for i := 0; i < 10; i++ {
		client := fmt.Sprintf("2001:db8:1:%x::1", i)
		r, err := s.LoginWith(context.Background(), client, "victim", "victim-password-123", "")
		if err != nil || r.Pending == "" {
			t.Fatal(err)
		}
		st, _, err := s.BeginStep2(r.Pending, client)
		if err != nil {
			continue // the username gate refuses some
		}
		steps = append(steps, st)
	}
	if len(steps) < 2 {
		t.Fatalf("only %d tickets passed the username gate", len(steps))
	}
	var wg sync.WaitGroup
	start := make(chan struct{})
	for _, st := range steps {
		wg.Add(1)
		go func(st *Step2) {
			defer wg.Done()
			<-start
			st.CheckTOTP(wrongTOTP(secret, *now))
		}(st)
	}
	close(start)
	wg.Wait()
	if n := s.secondFailures(uid); n > SecondFactorCap {
		t.Fatalf("count %d after %d parallel answers at 19 (cap %d)", n, len(steps), SecondFactorCap)
	}
	if _, locked := s.SecondLock(uid); !locked {
		t.Fatal("not locked at the cap")
	}
}

// A right code answered at the cap is refused, one below it works and gives its reservation back.
func TestR2ARightAnswerDoesNotUseUpTheCap(t *testing.T) {
	t.Parallel()
	s, _, _ := setup(t)
	now := fixedClock(s)
	uid, secret := r2UserWithTOTP(t, s, "victim")
	for i := 0; i < SecondFactorCap-1; i++ {
		s.noteSecondFailure(uid)
	}
	*now = now.Add(mfa.Period * time.Second)
	r, err := s.LoginWith(context.Background(), "9.9.9.9", "victim", "victim-password-123", "")
	if err != nil {
		t.Fatal(err)
	}
	st, _, err := s.BeginStep2(r.Pending, "9.9.9.9")
	if err != nil {
		t.Fatal(err)
	}
	if !one(st.CheckTOTP(mfa.Code(secret, *now))) {
		t.Fatal("a right code one below the cap was refused")
	}
	if n := s.secondFailures(uid); n != SecondFactorCap-1 {
		t.Fatalf("a right answer changed the count to %d", n)
	}
}

// Test speed: the bcrypt cost is an option (tests use MinCost); production keeps bcrypt.DefaultCost.
func TestR2ProductionBcryptCostIsTheDefault(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	st, err := storetest.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s, _, err := New(st, dir) // no options: what main.go gets
	if err != nil {
		t.Fatal(err)
	}
	if s.Cost != bcrypt.DefaultCost || bcrypt.DefaultCost < 10 {
		t.Fatalf("cost %d, default %d", s.Cost, bcrypt.DefaultCost)
	}
	var hash string
	if err := st.DB.QueryRow(`SELECT password_hash FROM users WHERE username=?`, AdminUsername).Scan(&hash); err != nil {
		t.Fatal(err)
	}
	if c, _ := bcrypt.Cost([]byte(hash)); c != bcrypt.DefaultCost {
		t.Fatalf("the initial admin hash has cost %d", c)
	}
}

func TestR2CostOptionReachesTheInitialAdminAndTheDummyHash(t *testing.T) {
	t.Parallel()
	s, _, _ := setup(t) // setup passes Cost: bcrypt.MinCost
	var hash string
	if err := s.db.DB.QueryRow(`SELECT password_hash FROM users WHERE username=?`, AdminUsername).Scan(&hash); err != nil {
		t.Fatal(err)
	}
	if c, _ := bcrypt.Cost([]byte(hash)); c != bcrypt.MinCost {
		t.Fatalf("the initial admin hash has cost %d", c)
	}
	if _, err := s.check(context.Background(), "", "x", false); err != nil {
		t.Fatal(err)
	}
	if c, _ := bcrypt.Cost(s.dummyHash); c != bcrypt.MinCost {
		t.Fatalf("the dummy hash has cost %d", c)
	}
	s2, _, _ := setup(t)
	if s2.dummyHash != nil {
		t.Fatal("the dummy hash is shared between services")
	}
}

// The cap over 72 hours, login and reauth mixed, a new client every time.
func TestR2GuessesOver72hLoginAndReauth(t *testing.T) {
	t.Parallel()
	s, _, _ := setup(t)
	now := fixedClock(s)
	uid, secret := r2UserWithTOTP(t, s, "victim")
	u, _ := s.UserByID(uid)
	sess, err := s.startSessionStage(u, s.mustHash(u.ID), 30*24*time.Hour, "password", StageFull)
	if err != nil {
		t.Fatal(err)
	}
	start := *now
	perDay := map[int]int{}
	for n := 1; now.Sub(start) < 72*time.Hour; n++ {
		client := fmt.Sprintf("2001:db8:%x:%x::1", n>>16, n&0xffff)
		day := int(now.Sub(start) / (24 * time.Hour))
		if n%2 == 0 {
			r, err := s.LoginWith(context.Background(), client, "victim", "victim-password-123", "")
			if err != nil || r.Pending == "" {
				t.Fatalf("password step refused: %v", err)
			}
			st, _, err := s.BeginStep2(r.Pending, client)
			if err != nil {
				*now = now.Add(s.MaxDelay + time.Second)
				continue
			}
			if _, locked := st.Locked(); locked {
				*now = now.Add(time.Hour)
				continue
			}
			if one(st.CheckTOTP(wrongTOTP(secret, *now))) {
				t.Fatal("hit")
			}
			st.Fail()
			perDay[day]++
		} else {
			switch err := s.Reauth(context.Background(), sess.Token, client, "totp", wrongTOTP(secret, *now)); err {
			case ErrBadCode:
				perDay[day]++
			case ErrThrottled:
				*now = now.Add(s.MaxDelay + time.Second)
			case ErrSecondLocked:
				*now = now.Add(time.Hour)
			default:
				t.Fatalf("unexpected %v", err)
			}
		}
	}
	for d, c := range perDay {
		if c > SecondFactorCap {
			t.Errorf("day %d: %d guesses", d, c)
		}
	}
}

// The audit row of a lock is written when the 20th wrong answer arrives, not when a right answer reserved the 20th count.
func TestR2ARightAnswerAtNineteenWritesNoLockRow(t *testing.T) {
	s, _, _ := setup(t)
	now := fixedClock(s)
	uid, secret := r2UserWithTOTP(t, s, "victim")
	var mu sync.Mutex
	rows := 0
	s.OnSecondLocked = func(string) { mu.Lock(); rows++; mu.Unlock() }
	count := func() int { mu.Lock(); defer mu.Unlock(); return rows }
	for i := 0; i < SecondFactorCap-1; i++ {
		s.noteSecondFailure(uid)
	}
	*now = now.Add(mfa.Period * time.Second)
	step := func(code string) bool {
		client := fmt.Sprintf("2001:db8:2:%x::1", now.Unix()%1000)
		r, err := s.LoginWith(context.Background(), client, "victim", "victim-password-123", "")
		if err != nil || r.Pending == "" {
			t.Fatal(err)
		}
		st, _, err := s.BeginStep2(r.Pending, client)
		if err != nil {
			t.Fatal(err)
		}
		return one(st.CheckTOTP(code))
	}
	if !step(mfa.Code(secret, *now)) {
		t.Fatal("a right code one below the cap was refused")
	}
	if n := count(); n != 0 {
		t.Fatalf("a right answer wrote %d lock rows", n)
	}
	*now = now.Add(time.Minute)
	if step(wrongTOTP(secret, *now)) {
		t.Fatal("wrong code accepted")
	}
	if n := count(); n != 1 {
		t.Fatalf("the 20th wrong answer wrote %d lock rows", n)
	}
	// the same through a reauth
	s2, _, _ := setup(t)
	now2 := fixedClock(s2)
	uid2, secret2 := r2UserWithTOTP(t, s2, "victim")
	rows = 0
	s2.OnSecondLocked = func(string) { mu.Lock(); rows++; mu.Unlock() }
	u, _ := s2.UserByID(uid2)
	sess, err := s2.startSessionStage(u, s2.mustHash(u.ID), time.Hour, "password", StageFull)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < SecondFactorCap-1; i++ {
		s2.noteSecondFailure(uid2)
	}
	rows = 0
	*now2 = now2.Add(mfa.Period * time.Second)
	if err := s2.Reauth(context.Background(), sess.Token, "1.2.3.4", "totp", mfa.Code(secret2, *now2)); err != nil {
		t.Fatal(err)
	}
	if n := count(); n != 0 {
		t.Fatalf("a right reauth wrote %d lock rows", n)
	}
	*now2 = now2.Add(time.Minute)
	if err := s2.Reauth(context.Background(), sess.Token, "1.2.3.5", "totp", wrongTOTP(secret2, *now2)); err != ErrBadCode {
		t.Fatal(err)
	}
	if n := count(); n != 1 {
		t.Fatalf("the 20th wrong reauth wrote %d lock rows", n)
	}
}
