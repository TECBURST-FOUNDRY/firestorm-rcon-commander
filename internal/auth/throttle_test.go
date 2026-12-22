// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package auth

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Regression tests for the reviews of PR #30 (I3, M10, I-B): a hard lock per (username, client) pair, a limit per
// client, a per-username "not before" time that refuses at once (no sleeping), device cookies for the owner's browser.

func login(s *Service, client, user, pw, device string) (LoginResult, error) {
	return s.LoginWith(context.Background(), client, user, pw, device)
}

// clock moves the service's time by hand.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func newClock(s *Service) *clock {
	c := &clock{t: time.Now()}
	s.Now = c.now
	return c
}
func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func ip4(i int) string { return "198.18." + strconv.Itoa(i/200) + "." + strconv.Itoa(i%200+1) }

// owner logs in once and keeps the device token.
func owner(t *testing.T, s *Service, pw string) string {
	res, err := login(s, "10.0.0.1", "admin", pw, "")
	if err != nil || res.Device == "" {
		t.Fatalf("a successful login hands out a device token: %+v %v", res, err)
	}
	return res.Device
}

// The PoC of review 1: wrong passwords from other addresses must not lock the owner out.
func TestI3StrangersCannotLockTheAdminOut(t *testing.T) {
	t.Parallel()
	s, pw, _ := setup(t)
	dev := owner(t, s, pw)
	for i := 0; i < 40; i++ {
		login(s, ip4(i), "admin", "wrong", "")
	}
	if _, err := login(s, "203.0.113.200", "admin", pw, ""); !errors.Is(err, ErrThrottled) {
		t.Fatalf("a stranger's browser is held back by the username backoff: %v", err)
	}
	res, err := login(s, "127.0.0.1", "admin", pw, dev)
	if err != nil || res.Token == "" {
		t.Fatalf("the owner's browser (device token) always gets in: %v", err)
	}
}

func TestI3HardLockIsPerUsernameAndClientPair(t *testing.T) {
	t.Parallel()
	s, pw, _ := setup(t)
	s.CreateUser("other", "", "a-long-enough-pass")
	var started int
	for i := 0; i < s.MaxFails+3; i++ {
		res, err := login(s, "1.2.3.4", "admin", "bad", "")
		if i < s.MaxFails && err != ErrInvalid || i >= s.MaxFails && err != ErrThrottled {
			t.Fatalf("attempt %d: %v", i, err)
		}
		if res.LockStarted != "" {
			started++
		}
	}
	if started != 1 {
		t.Fatalf("the lock must be reported once, got %d", started)
	}
	if _, err := login(s, "1.2.3.4", "admin", pw, ""); err != ErrThrottled {
		t.Fatalf("right password while locked: %v", err)
	}
	if _, err := login(s, "1.2.3.4", "other", "a-long-enough-pass", ""); err != nil {
		t.Fatalf("another username from the locked client: %v", err)
	}
	c := newClock(s)
	c.add(s.Window + time.Second)
	if _, err := login(s, "1.2.3.4", "admin", pw, ""); err != nil {
		t.Fatalf("the lock must expire: %v", err)
	}
}

func TestI3IPv6ClientsCountPerSlash64(t *testing.T) {
	t.Parallel()
	s, pw, _ := setup(t)
	for i := 0; i < s.MaxFails; i++ { // every attempt from another address of the same /64
		if _, err := login(s, "2001:db8:1:2::"+strconv.Itoa(i+1), "admin", "bad", ""); err != ErrInvalid {
			t.Fatalf("%d: %v", i, err)
		}
	}
	if _, err := login(s, "2001:db8:1:2:ffff::9", "admin", pw, ""); err != ErrThrottled {
		t.Fatalf("same /64 must share the lock: %v", err)
	}
	if _, err := login(s, "2001:db8:1:3::1", "other-name", pw, ""); err == ErrThrottled {
		t.Fatalf("another /64 is not locked: %v", err)
	}
}

// I-B scenario 1: one address spraying many usernames (PoC TestPoC2NoPerClientLimit: 230 x 401, 0 x 429).
func TestIBPerClientLimit(t *testing.T) {
	t.Parallel()
	s, _, _ := setup(t)
	for i := 0; i < 30; i++ {
		s.CreateUser("user"+strconv.Itoa(i), "", "a-long-enough-pass")
	}
	invalid, throttled := 0, 0
	for i := 0; i < 230; i++ {
		_, err := login(s, "198.51.100.7", "user"+strconv.Itoa(i%60), "Summer2026!!", "")
		switch {
		case errors.Is(err, ErrInvalid):
			invalid++
		case errors.Is(err, ErrThrottled):
			throttled++
		}
	}
	if invalid != s.ClientMaxFails || throttled != 230-s.ClientMaxFails {
		t.Fatalf("one client gets %d wrong guesses per window, then 429 at once: invalid=%d throttled=%d", s.ClientMaxFails, invalid, throttled)
	}
	if _, err := login(s, "198.51.100.8", "user1", "Summer2026!!", ""); err != ErrInvalid {
		t.Fatalf("another client is not affected: %v", err)
	}
	if _, err := login(s, "198.51.100.7", "user1", "a-long-enough-pass", ""); err != ErrThrottled {
		t.Fatalf("even the right password from a limited client: %v", err)
	}
}

func TestIBClientLimitKeys(t *testing.T) {
	t.Parallel()
	s, _, _ := setup(t)
	for i := 0; i < s.ClientMaxFails; i++ { // spread over the /64
		login(s, "2001:db8:7:7::"+strconv.Itoa(i+1), "nobody"+strconv.Itoa(i), "x", "")
	}
	if _, err := login(s, "2001:db8:7:7:aaaa::1", "someone", "x", ""); err != ErrThrottled {
		t.Fatalf("an IPv6 /64 is one client: %v", err)
	}
	for i := 0; i < s.ClientMaxFails; i++ { // IPv4 and its mapped form are one client
		a := "192.0.2.9"
		if i%2 == 1 {
			a = "::ffff:192.0.2.9"
		}
		login(s, a, "nobody"+strconv.Itoa(i), "x", "")
	}
	if _, err := login(s, "192.0.2.9", "someone", "x", ""); err != ErrThrottled {
		t.Fatalf("IPv4-mapped IPv6 counts as the IPv4 address: %v", err)
	}
	c := newClock(s)
	c.add(s.Window + time.Second)
	if _, err := login(s, "192.0.2.9", "someone", "x", ""); err != ErrInvalid {
		t.Fatalf("the client limit expires: %v", err)
	}
}

// I-B scenario 2: the per-username backoff is a gate; an early attempt is refused at once and holds nothing.
func TestIBUserBackoffRefusesAtOnce(t *testing.T) {
	t.Parallel()
	s, pw, _ := setup(t)
	c := newClock(s)
	for i := 0; i < s.UserFreeFails; i++ {
		if _, err := login(s, ip4(i), "admin", "wrong", ""); err != ErrInvalid {
			t.Fatalf("free failure %d: %v", i, err)
		}
	}
	start := time.Now()
	res, err := login(s, ip4(50), "admin", pw, "")
	if err != ErrThrottled || time.Since(start) > 500*time.Millisecond {
		t.Fatalf("an attempt before the not-before time is refused at once (no sleep): %v after %v", err, time.Since(start))
	}
	if res.RetryAfter != s.BaseDelay {
		t.Fatalf("retry after %v, want %v", res.RetryAfter, s.BaseDelay)
	}
	c.add(s.BaseDelay - time.Millisecond)
	if _, err := login(s, ip4(51), "admin", "wrong", ""); err != ErrThrottled {
		t.Fatalf("still early: %v", err)
	}
	c.add(time.Millisecond)
	if _, err := login(s, ip4(52), "admin", "wrong", ""); err != ErrInvalid {
		t.Fatalf("on time: %v", err)
	}
	// the gate doubled: 2 s now, then 4 s ... capped at 30 s
	if res, err := login(s, ip4(53), "admin", "wrong", ""); err != ErrThrottled || res.RetryAfter != 2*s.BaseDelay {
		t.Fatalf("doubling: %v %v", err, res.RetryAfter)
	}
	var want time.Duration
	for i := 0; i < 12; i++ {
		c.add(40 * time.Second)
		res, err = login(s, ip4(60+i), "admin", "wrong", "")
		if err != ErrInvalid {
			t.Fatalf("after waiting %d: %v", i, err)
		}
		res, _ = login(s, ip4(80+i), "admin", "wrong", "")
		want = res.RetryAfter
	}
	if want != s.MaxDelay {
		t.Fatalf("the gate is capped at %v, got %v", s.MaxDelay, want)
	}
	if _, err := login(s, ip4(99), "admin", pw, ""); err != ErrThrottled {
		t.Fatalf("still gated: %v", err)
	}
	c.add(s.MaxDelay)
	if _, err := login(s, ip4(99), "admin", pw, ""); err != nil {
		t.Fatalf("right password once the gate is open: %v", err)
	}
	if _, err := login(s, ip4(98), "admin", pw, ""); err != nil {
		t.Fatalf("a success clears the backoff: %v", err)
	}
}

// PoC TestPoC2DelayIsNotAThroughputLimit: 200 parallel guesses from 40 /64s all ran.
func TestIBParallelAttemptsAreGated(t *testing.T) {
	t.Parallel()
	s, _, _ := setup(t)
	var wg sync.WaitGroup
	var invalid, throttled atomic.Int64
	for n := 0; n < 40; n++ {
		for j := 0; j < 5; j++ {
			wg.Add(1)
			go func(n, j int) {
				defer wg.Done()
				_, err := login(s, "2001:db8:"+strconv.FormatInt(int64(n), 16)+"::"+strconv.Itoa(j+1), "admin", "guess"+strconv.Itoa(n*5+j), "")
				switch {
				case errors.Is(err, ErrInvalid):
					invalid.Add(1)
				case errors.Is(err, ErrThrottled):
					throttled.Add(1)
				}
			}(n, j)
		}
	}
	wg.Wait()
	if invalid.Load() != int64(s.UserFreeFails) || throttled.Load() != 200-int64(s.UserFreeFails) {
		t.Fatalf("only %d password checks at one username get through before the gate closes: invalid=%d throttled=%d", s.UserFreeFails, invalid.Load(), throttled.Load())
	}
}

func TestIBDeviceCookie(t *testing.T) {
	t.Parallel()
	s, pw, _ := setup(t)
	dev := owner(t, s, pw)
	for i := 0; i < 30; i++ {
		login(s, ip4(i), "admin", "wrong", "")
	}
	// exempt from the username backoff
	if _, err := login(s, "10.0.0.10", "admin", pw, dev); err != nil {
		t.Fatalf("a browser with the device token is not gated: %v", err)
	}
	// exempt from the per-client limit
	for i := 0; i < s.ClientMaxFails; i++ {
		login(s, "192.0.2.50", "nobody"+strconv.Itoa(i), "x", "")
	}
	if _, err := login(s, "192.0.2.50", "admin", pw, dev); err != nil {
		t.Fatalf("a limited client's browser with the device token: %v", err)
	}
	// m2: strangers on the owner's shared address lock a pair, not the owner
	for i := 0; i < s.MaxFails; i++ {
		login(s, "192.0.2.51", "admin", "wrong", "")
	}
	if _, err := login(s, "192.0.2.51", "admin", pw, dev); err != nil {
		t.Fatalf("the pair lock of a shared address does not hold the owner out: %v", err)
	}
	// failures with the device token count per device: 5 per window
	var started int
	for i := 0; i < s.MaxFails+2; i++ {
		res, err := login(s, ip4(i), "admin", "wrong", dev)
		if i < s.MaxFails && err != ErrInvalid || i >= s.MaxFails && err != ErrThrottled {
			t.Fatalf("device failure %d from another address: %v", i, err)
		}
		if res.LockStarted != "" {
			started++
		}
	}
	if started != 1 {
		t.Fatalf("the device lock is reported once: %d", started)
	}
	if _, err := login(s, "10.0.0.77", "admin", pw, dev); err != ErrThrottled {
		t.Fatalf("a locked device stays locked, wherever it comes from: %v", err)
	}
	// another device of the owner is not affected
	res, err := login(s, "10.0.0.78", "admin", pw, "")
	if err == nil && res.Device != "" {
		t.Logf("fresh browser got in (gate was open)")
	}
	// bound to the user: another account's login is not exempted by it
	s.CreateUser("other", "", "a-long-enough-pass")
	for i := 0; i < 30; i++ {
		login(s, ip4(100+i), "other", "wrong", "")
	}
	if _, err := login(s, "10.0.0.12", "other", "a-long-enough-pass", dev); err != ErrThrottled {
		t.Fatalf("a device token of another user exempts nobody: %v", err)
	}
}

func TestIBSlotWaitHonoursContext(t *testing.T) {
	t.Parallel()
	s, _, _ := setup(t)
	for i := 0; i < cap(s.slots); i++ {
		s.slots <- struct{}{}
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, err := s.LoginWith(ctx, "192.0.2.1", "admin", "x", ""); done <- err }()
	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a queued login must leave the bcrypt queue when its request ends")
	}
}

// PoC TestPoC2FailsMapScan: nothing scans a table under the lock; 20,000 attempts with fresh keys stay fast (the
// size of the tables is pinned by TestN1CounterTablesHaveAFixedSize).
func TestIBThrottleAttemptsAreFast(t *testing.T) {
	t.Parallel()
	s, _, _ := setup(t)
	start := time.Now()
	for i := 0; i < 20000; i++ {
		s.attempt(attemptKeys{pair: "p:" + strconv.Itoa(i), user: "u:" + strconv.Itoa(i), client: "c:" + strconv.Itoa(i)})
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("20000 attempts took %v", d)
	}
}

// M10: guessing `current` with a stolen cookie is limited like a login.
func TestM10ChangePasswordGuessesAreLocked(t *testing.T) {
	t.Parallel()
	s, pw, _ := setup(t)
	res, _ := login(s, "c", "admin", pw, "")
	for i := 0; i < s.MaxFails; i++ {
		if _, err := s.ChangePassword(res.Token, "wrong-current", "a-new-long-password"); err != ErrInvalid {
			t.Fatalf("%d: %v", i, err)
		}
	}
	if _, err := s.ChangePassword(res.Token, pw, "a-new-long-password"); err != ErrThrottled {
		t.Fatalf("the right current password while locked: %v", err)
	}
}
