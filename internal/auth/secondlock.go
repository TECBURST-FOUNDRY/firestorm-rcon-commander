// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package auth

import (
	"errors"
	"time"
)

// The cap on wrong second-factor answers (review of PR #54, I1). The per-client and per-username throttles only pace
// the guesses of a TOTP code (a million codes, three accepted at a time); a known password and a stream of new
// clients still made thousands of guesses a day. So each account also counts its wrong TOTP and recovery-code
// answers, whatever the client, in an exact table keyed by user id (second review, minor 2: a hashed slot shared by
// two accounts could show or reset the other's count). Only accounts that took a wrong answer are in it, so it is
// bounded by the number of accounts, and an entry whose window ended is dropped. At the cap the account refuses TOTP answers until the window ends. Recovery codes (about 59 bits each,
// spent once) and passkeys cannot be guessed, so they stay usable; so do an admin reset and
// the command line reset, which clear the count.
const (
	// SecondFactorCap is the most wrong TOTP or recovery-code answers an account takes per window.
	SecondFactorCap = 20
	// SecondFactorWindow is the fixed window of the cap, counted from the first wrong answer in it.
	SecondFactorWindow = 24 * time.Hour
)

// ErrSecondLocked: the account reached SecondFactorCap wrong answers, TOTP is refused until the window ends.
var ErrSecondLocked = errors.New("auth: second factor locked")

// secondEntry is the count of one account: the window start, the wrong answers in it (and reservations of answers
// being checked) and whether reaching the cap was reported.
type secondEntry struct {
	start    time.Time
	n        int
	notified bool
}

// secondLive returns the live entry of an account (nil: none), dropping it when its window ended; the caller holds
// s.mu. Entries of other accounts whose window ended go too once the table has grown, so it stays small.
func (s *Service) secondLive(userID string, now time.Time) *secondEntry {
	if len(s.second) >= s.secondSweep {
		for id, e := range s.second {
			if now.Sub(e.start) > SecondFactorWindow {
				delete(s.second, id)
			}
		}
		s.secondSweep = max(secondSweepMin, 2*len(s.second))
	}
	e := s.second[userID]
	if e != nil && now.Sub(e.start) > SecondFactorWindow {
		delete(s.second, userID)
		return nil
	}
	return e
}

const secondSweepMin = 256

// secondAdd counts one answer of an account (a reservation or a wrong one); the caller holds s.mu.
func (s *Service) secondAdd(userID string, now time.Time) *secondEntry {
	e := s.secondLive(userID, now)
	if e == nil {
		e = &secondEntry{start: now}
		s.second[userID] = e
	}
	e.n++
	return e
}

// secondReport says whether reaching the cap is new and must be announced (audit row); the caller holds s.mu. It is
// asked only for wrong answers: a reservation that a right answer gives back must not announce a lock.
func (s *Service) secondReport(e *secondEntry) bool {
	if e.n >= SecondFactorCap && !e.notified {
		e.notified = true
		return true
	}
	return false
}

// SecondLock says whether an account is at the cap and when the window ends.
func (s *Service) SecondLock(userID string) (until time.Time, locked bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.secondLive(userID, s.Now())
	if e == nil || e.n < SecondFactorCap {
		return time.Time{}, false
	}
	return e.start.Add(SecondFactorWindow), true
}

// secondRetry is how long until the lock of an account ends (0 = not locked).
func (s *Service) secondRetry(userID string) time.Duration {
	if until, ok := s.SecondLock(userID); ok {
		return max(until.Sub(s.Now()), time.Second)
	}
	return 0
}

// secondFailures is the count of an account (tests).
func (s *Service) secondFailures(userID string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e := s.secondLive(userID, s.Now()); e != nil {
		return e.n
	}
	return 0
}

// secondEntries is the number of accounts in the table (tests).
func (s *Service) secondEntries() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.secondSweep = 0 // sweep now
	s.secondLive("", s.Now())
	return len(s.second)
}

// reserveSecond checks the cap and counts the answer about to be checked in one step (review 2, minor 1: parallel
// answers all passed a separate check before any was counted). false: the account is at the cap, nothing is counted.
// The caller gives the reservation back with releaseSecond when the answer was right, so only wrong answers stay.
func (s *Service) reserveSecond(userID string) (e *secondEntry, ok bool) {
	s.mu.Lock()
	now := s.Now()
	if cur := s.secondLive(userID, now); cur != nil && cur.n >= SecondFactorCap {
		s.mu.Unlock()
		return nil, false
	}
	e = s.secondAdd(userID, now)
	s.mu.Unlock()
	return e, true
}

// secondWrong turns a reservation into a wrong answer: reaching the cap is reported once.
func (s *Service) secondWrong(userID string, e *secondEntry) {
	s.mu.Lock()
	report := s.second[userID] == e && s.secondReport(e)
	s.mu.Unlock()
	if report && s.OnSecondLocked != nil {
		s.OnSecondLocked(userID)
	}
}

// releaseSecond takes back the reservation of a right answer (unless its window ended meanwhile).
func (s *Service) releaseSecond(userID string, e *secondEntry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.second[userID] == e && e.n > 0 {
		e.n--
		if e.n == 0 {
			delete(s.second, userID)
		}
	}
}

// noteSecondFailure counts one wrong recovery-code answer of an account (they are never refused for the cap: a code
// cannot be guessed); reaching the cap is reported once.
func (s *Service) noteSecondFailure(userID string) {
	s.mu.Lock()
	report := s.secondReport(s.secondAdd(userID, s.Now()))
	s.mu.Unlock()
	if report && s.OnSecondLocked != nil {
		s.OnSecondLocked(userID)
	}
}

// clearSecondLock forgets the wrong answers of an account (an admin reset, the command line reset).
func (s *Service) clearSecondLock(userID string) {
	s.mu.Lock()
	delete(s.second, userID)
	s.mu.Unlock()
}

// Locked says whether the account of this second step is at its cap (TOTP answers are refused) and for how long.
func (st *Step2) Locked() (retry time.Duration, locked bool) {
	r := st.s.secondRetry(st.p.userID)
	return r, r > 0
}
