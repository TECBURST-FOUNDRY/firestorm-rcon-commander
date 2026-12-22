// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package auth

import (
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// I1: parallel wrong guesses are counted before bcrypt runs, so no more than
// MaxFails of them are ever checked.
func TestThrottleHoldsUnderParallelRequests(t *testing.T) {
	t.Parallel()
	s, _, _ := setup(t)
	var invalid, throttled atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 64; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			switch _, _, err := s.Login("1.2.3.4", "admin", "wrong-guess"); err {
			case ErrInvalid:
				invalid.Add(1)
			case ErrThrottled:
				throttled.Add(1)
			}
		}()
	}
	wg.Wait()
	if int(invalid.Load()) != s.MaxFails || throttled.Load() != 64-int32(s.MaxFails) {
		t.Fatalf("checked %d (max %d), throttled %d", invalid.Load(), s.MaxFails, throttled.Load())
	}
}

// A right password is not a guess: it is not counted, but it does not forgive earlier failures either (counters
// are shared slots and never reset: N1).
func TestSuccessIsNotCountedAndForgivesNothing(t *testing.T) {
	t.Parallel()
	s, pw, _ := setup(t)
	for i := 0; i < s.MaxFails-1; i++ {
		if _, _, err := s.Login("1.2.3.4", "admin", "wrong"); err != ErrInvalid {
			t.Fatalf("failure %d: %v", i, err)
		}
	}
	for i := 0; i < 3; i++ { // successes between the failures cost nothing
		if _, _, err := s.Login("1.2.3.4", "admin", pw); err != nil {
			t.Fatalf("right password %d refused: %v", i, err)
		}
	}
	if _, _, err := s.Login("1.2.3.4", "admin", "wrong"); err != ErrInvalid {
		t.Fatalf("the last free failure: %v", err)
	}
	if _, _, err := s.Login("1.2.3.4", "admin", pw); err != ErrThrottled {
		t.Fatalf("the failures stay counted for the window: %v", err)
	}
}

// M1: bcrypt reads 72 bytes only; a longer password is refused, not a 500.
func TestChangePasswordTooLong(t *testing.T) {
	t.Parallel()
	s, pw, _ := setup(t)
	tok, _, _ := s.Login("c", "admin", pw)
	if _, err := s.ChangePassword(tok, pw, strings.Repeat("a", 73)); err != ErrTooLong {
		t.Fatalf("got %v", err)
	}
	if _, err := s.ChangePassword(tok, pw, strings.Repeat("a", 72)); err != nil {
		t.Fatalf("72 bytes: %v", err)
	}
}

// Review 2 (PoC ClientKey): the client a throttle counts.
func TestClientKeyForms(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"::ffff:203.0.113.9": "203.0.113.9", "203.0.113.9": "203.0.113.9", "2001:db8:1:2:3:4:5:6": "2001:db8:1:2::/64",
		"2001:db8:1:2:ffff::1": "2001:db8:1:2::/64", "fe80::1%eth0": "fe80::/64", "fe80::1%eth1": "fe80::/64",
	} {
		if got := ClientKey(in); got != want {
			t.Errorf("%q -> %q, want %q", in, got, want)
		}
	}
}

// Review 2 (PoC DeviceToken): bound to the user and to the password hash; forged and empty macs are refused.
func TestDeviceTokenBinding(t *testing.T) {
	t.Parallel()
	s, pw, _ := setup(t)
	s.CreateUser("bob", "", "a-long-enough-pass")
	r, err := login(s, "198.51.100.1", "admin", pw, "")
	if err != nil {
		t.Fatal(err)
	}
	var adminID, bobID, ah, bh string
	s.db.DB.QueryRow(`SELECT id,password_hash FROM users WHERE username='admin'`).Scan(&adminID, &ah)
	s.db.DB.QueryRow(`SELECT id,password_hash FROM users WHERE username='bob'`).Scan(&bobID, &bh)
	if !s.validDevice(adminID, ah, r.Device) || s.validDevice(bobID, bh, r.Device) {
		t.Fatal("valid for its user only")
	}
	if s.validDevice(adminID, ah, "abc.def") || s.validDevice(adminID, ah, "abc.") || s.validDevice(adminID, ah, "") {
		t.Fatal("forged tokens")
	}
	if _, err := s.ChangePassword(r.Token, pw, "another-long-password"); err != nil {
		t.Fatal(err)
	}
	s.db.DB.QueryRow(`SELECT password_hash FROM users WHERE username='admin'`).Scan(&ah)
	if s.validDevice(adminID, ah, r.Device) {
		t.Fatal("a password change retires the device token")
	}
}
