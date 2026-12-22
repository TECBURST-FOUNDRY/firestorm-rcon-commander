// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package idp

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"sync"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
)

// Run refreshes identities once a minute until ctx ends.
func (s *Service) Run(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.Sweep(ctx)
		}
	}
}

// Limits of one pass of the refresher: a provider's refreshes (a few at a time) must be done within
// providerBatch, so a provider that does not answer cannot hold the others back.
const (
	providerBatch   = 2 * time.Minute
	providerWorkers = 4
)

// Sweep is one pass of the refresher. First, without any network, the groups
// past their time end. Then the identities due for a refresh are read again,
// every provider on its own, and Sweep waits for all of them. A provider that
// was down longer than the grace is still tried: the expiry does not end the
// attempts, so an identity removed meanwhile is noticed.
func (s *Service) Sweep(ctx context.Context) {
	s.gmu.RLock()
	all := make([]ident, 0, len(s.idents))
	for _, i := range s.idents {
		all = append(all, i)
	}
	s.gmu.RUnlock()
	now := s.Now()
	due := map[string][]string{}
	for _, i := range all {
		if !now.Before(i.ValidUntil) {
			s.expire(i.UserID)
		}
		retry := RetryEvery
		if i.Refused { // asked again now and then (the person may have rejoined), not every few minutes
			retry = RefreshEvery
		}
		if i.Refreshable && !now.Before(i.LastOK.Add(RefreshEvery)) && !now.Before(i.LastTry.Add(retry)) {
			due[i.ProviderID] = append(due[i.ProviderID], i.UserID)
		}
	}
	var wg sync.WaitGroup
	for _, users := range due {
		wg.Add(1)
		go func(users []string) {
			defer wg.Done()
			bctx, cancel := context.WithTimeout(ctx, providerBatch)
			defer cancel()
			work := make(chan string)
			var workers sync.WaitGroup
			for n := 0; n < providerWorkers && n < len(users); n++ {
				workers.Add(1)
				go func() {
					defer workers.Done()
					for id := range work {
						s.RefreshUser(bctx, id)
					}
				}()
			}
			for _, id := range users {
				if bctx.Err() != nil {
					break
				}
				work <- id
			}
			close(work)
			workers.Wait()
		}(users)
	}
	wg.Wait()
	if s.AfterSweep != nil {
		s.AfterSweep()
	}
}

// subjectOf is the provider subject linked to a user.
func (s *Service) subjectOf(userID string) (string, bool) {
	var sub string
	err := s.db.DB.QueryRow(`SELECT external_id FROM users WHERE id=? AND provider<>'local' AND disabled=0`, userID).Scan(&sub)
	return sub, err == nil && sub != ""
}

func (s *Service) lost(userID, reason string) {
	if s.OnLost != nil {
		s.OnLost(userID, reason)
	}
}

// expire clears the groups of an identity whose time is over, once.
func (s *Service) expire(userID string) {
	l := s.userLock(userID)
	l.Lock()
	defer l.Unlock()
	s.gmu.RLock()
	i, ok := s.idents[userID]
	s.gmu.RUnlock()
	if !ok || len(i.Groups) == 0 || s.Now().Before(i.ValidUntil) {
		return
	}
	s.clearGroups(userID, i, false)
	s.lost(userID, "groups expired")
}

// refuse is clearGroups for a definitive refusal: the identity also stops counting as able to log in
// until the person logs in again.
func (s *Service) refuse(userID string, i ident, dropRefresh bool) {
	s.clearGroups(userID, i, dropRefresh)
	s.stored("mark the identity refused", userID, `UPDATE identities SET refused=1 WHERE user_id=?`, userID)
	s.gmu.Lock()
	cur := s.idents[userID]
	cur.Refused = true
	s.idents[userID] = cur
	s.gmu.Unlock()
}

// clearGroups stores an empty group list (and, when the provider no longer
// accepts the refresh token, forgets it).
func (s *Service) clearGroups(userID string, i ident, dropRefresh bool) {
	q := `UPDATE identities SET groups='[]',valid_until=? WHERE user_id=?`
	if dropRefresh {
		q = `UPDATE identities SET groups='[]',valid_until=?,refresh_enc='' WHERE user_id=?`
	}
	s.stored("store the cleared groups", userID, q, store.Time(s.Now()), userID)
	i.Groups, i.ValidUntil = nil, s.Now()
	if dropRefresh {
		i.Refreshable = false
	}
	s.gmu.Lock()
	s.idents[userID] = i
	s.gmu.Unlock()
}

// RefreshUser reads one user's groups again with the stored refresh token. A
// provider that is down or slow changes nothing (the groups keep their time and
// run out at it); a definitive answer clears them now; a good answer replaces
// them and extends the time. It never adds a group that the provider did not
// just report.
func (s *Service) RefreshUser(ctx context.Context, userID string) {
	l := s.userLock(userID)
	l.Lock()
	defer l.Unlock()
	s.gmu.RLock()
	i, ok := s.idents[userID]
	s.gmu.RUnlock()
	if !ok {
		return
	}
	p, ok := s.Get(i.ProviderID)
	subject, linked := s.subjectOf(userID)
	if !ok || !p.Enabled || !linked {
		return // Groups() is empty while the provider is not usable
	}
	var sealed string
	if err := s.db.DB.QueryRow(`SELECT refresh_enc FROM identities WHERE user_id=?`, userID).Scan(&sealed); err != nil || sealed == "" {
		return
	}
	refresh, err := s.box.Open(sealed, refreshAAD(userID))
	if err != nil {
		log.Printf("idp: refresh of %s: stored token unreadable", userID)
		return
	}
	now := s.Now()
	s.stored("store the time of the try", userID, `UPDATE identities SET last_try_at=? WHERE user_id=?`, store.Time(now), userID)
	i.LastTry = now
	cctx, cancel := context.WithTimeout(s.withClient(ctx, p), 30*time.Second)
	defer cancel()
	var id Identity
	// the token request of a refresh may rotate the refresh token: the new one is stored the moment that request has
	// answered, before anything else can fail (a slow member request, a restart): the old one is spent
	keep := func(rotated string) { s.keepRotated(userID, refresh, rotated) }
	switch p.Kind {
	case KindOIDC:
		id, err = s.refreshOIDC(cctx, p, subject, refresh, keep)
	case KindDiscord:
		id, err = s.refreshDiscord(cctx, p, subject, refresh, keep)
	}
	switch {
	case err == nil:
		before := s.groupsNow(i)
		raw, _ := json.Marshal(nonNil(id.Groups))
		valid := now.Add(s.validFor(true))
		sealedNew := sealed
		if id.Refresh != "" && id.Refresh != refresh {
			if sn, e := s.box.Seal(id.Refresh, refreshAAD(userID)); e == nil {
				sealedNew = sn
			}
		}
		s.stored("store the refreshed groups", userID, `UPDATE identities SET groups=?,last_ok_at=?,valid_until=?,refresh_enc=?,refused=0 WHERE user_id=?`, string(raw), store.Time(now), store.Time(valid), sealedNew, userID)
		i.Groups, i.LastOK, i.ValidUntil, i.Refused = nonNil(id.Groups), now, valid, false
		s.gmu.Lock()
		s.idents[userID] = i
		s.gmu.Unlock()
		if !sameSet(before, i.Groups) {
			s.lost(userID, "groups changed")
		}
	case errors.Is(err, ErrRevoked) || errors.Is(err, ErrNotInGuild):
		log.Printf("idp: refresh of %s at %s: %s", userID, p.ID, codeOf(err))
		s.refuse(userID, i, errors.Is(err, ErrRevoked))
		// always: a person whose access is a direct binding has no groups to lose, but the
		// provider no longer vouches for the login, and nothing would ask again
		s.lost(userID, "provider ended access: "+codeOf(err))
	default: // provider error: keep what is known until its time is over
		log.Printf("idp: refresh of %s at %s: %s (groups kept until %s)", userID, p.ID, codeOf(err), i.ValidUntil.Format(time.RFC3339))
		s.gmu.Lock()
		s.idents[userID] = i
		s.gmu.Unlock()
	}
}

// keepRotated stores the refresh token the provider issued at the token request of a refresh, at once: the old one
// is spent, so without this a failure later in the refresh (or a restart) would leave the next try refused although
// the provider is fine again. A refresh that ends well stores the same token again with the groups.
func (s *Service) keepRotated(userID, old, rotated string) {
	if rotated == "" || rotated == old {
		return
	}
	sealed, err := s.box.Seal(rotated, refreshAAD(userID))
	if err != nil {
		log.Printf("idp: could not seal the rotated refresh token of %s", userID)
		return
	}
	s.stored("store the rotated refresh token", userID, `UPDATE identities SET refresh_enc=? WHERE user_id=?`, sealed, userID)
}

// stored writes a change of an identity that memory already holds. Memory is what decides (Groups, Refused), so a
// failed write cannot grant anything while the commander runs; it is logged. Only a restart before the next sweep
// reads the old row back (the groups it holds end at its valid_until, and the sweep asks the provider again).
func (s *Service) stored(what, userID, q string, args ...any) {
	if _, err := s.db.DB.Exec(q, args...); err != nil {
		log.Printf("idp: could not %s for %s: %v", what, userID, err)
	}
}

func (s *Service) groupsNow(i ident) []string {
	if !s.Now().Before(i.ValidUntil) {
		return nil
	}
	return i.Groups
}

func nonNil(g []string) []string {
	if g == nil {
		return []string{}
	}
	return g
}
