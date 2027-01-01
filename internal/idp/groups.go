// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package idp

import (
	"encoding/json"
	"log"
	"sort"
	"sync"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
)

// Refresh timing. Groups are read at login and then every RefreshEvery with
// the stored refresh token. While the provider answers with errors the last
// known groups stay for at most Grace beyond that (never longer, whatever
// the refresher does: access checks look at the time), and a failed attempt is
// retried after RetryEvery. Without a refresh token the groups last
// RefreshEvery and the user must log in again.
const (
	RefreshEvery = time.Hour
	Grace        = 3 * time.Hour
	RetryEvery   = 5 * time.Minute
)

// ident is the linked identity of a provider user: its groups (subjects) and
// until when they count.
type ident struct {
	UserID      string
	ProviderID  string
	Groups      []string
	LastOK      time.Time
	ValidUntil  time.Time
	LastTry     time.Time
	Refreshable bool
	// Refused: the provider ended this identity (invalid_grant, left the guild); until the person logs in
	// again it does not count as able to log in.
	Refused bool
}

func (s *Service) reloadGroups() error {
	rows, err := s.db.DB.Query(`SELECT user_id,provider_id,groups,last_ok_at,valid_until,last_try_at,CASE WHEN refresh_enc!='' THEN 1 ELSE 0 END,refused FROM identities`)
	if err != nil {
		return err
	}
	defer rows.Close()
	m := map[string]ident{}
	for rows.Next() {
		var i ident
		var raw, ok, valid, try string
		var ref, refused int
		if err := rows.Scan(&i.UserID, &i.ProviderID, &raw, &ok, &valid, &try, &ref, &refused); err != nil {
			return err
		}
		if err := store.ReadJSON(raw, &i.Groups); err != nil {
			log.Printf("idp: account %s is in no group: %v. The next sign-in through the provider reads them again", i.UserID, err)
			i.Groups = nil
		}
		i.LastOK, i.ValidUntil, i.LastTry, i.Refreshable = store.ParseTime(ok), store.ParseTime(valid), store.ParseTime(try), ref != 0
		i.Refused = refused != 0
		m[i.UserID] = i
	}
	if err := rows.Err(); err != nil {
		return err
	}
	s.gmu.Lock()
	s.idents = m
	s.gmu.Unlock()
	return nil
}

func (s *Service) userLock(id string) *sync.Mutex {
	m, _ := s.ulocks.LoadOrStore(id, &sync.Mutex{})
	return m.(*sync.Mutex)
}

// Groups returns the group subjects a user holds now: those of its identity
// that are still valid, and only while the provider is usable. This is
// evaluated on every request; it never reads the network.
func (s *Service) Groups(userID string) []string {
	s.gmu.RLock()
	i, ok := s.idents[userID]
	s.gmu.RUnlock()
	if !ok || len(i.Groups) == 0 || !s.Now().Before(i.ValidUntil) || !s.Usable(i.ProviderID) {
		return nil
	}
	return append([]string(nil), i.Groups...)
}

// unanswered says that the provider can be asked about this identity and has not answered since the start. It is over
// with an answer (groups or a refusal) and at the latest Grace after the start; it is never so for an account without
// an identity or an identity without a refresh token.
func (s *Service) unanswered(userID string) (ident, bool) {
	s.gmu.RLock()
	i, ok := s.idents[userID]
	s.gmu.RUnlock()
	return i, ok && i.Refreshable && !i.Refused && i.LastOK.Before(s.started) &&
		s.Now().Before(s.started.Add(Grace)) && s.Usable(i.ProviderID)
}

// RefreshDue says that a refresh of the user fell due while the commander was not running and was not tried yet: the
// provider may have closed the account or taken a group away. A decision that can wait waits for the try.
func (s *Service) RefreshDue(userID string) bool {
	i, open := s.unanswered(userID)
	return open && i.LastTry.Before(s.started) && !s.Now().Before(i.LastOK.Add(RefreshEvery))
}

// GroupsUnread says that the groups of a user ran out and the provider has not answered since the start, also not at a
// try that failed: no groups then means "not known".
func (s *Service) GroupsUnread(userID string) bool {
	i, open := s.unanswered(userID)
	return open && !s.Now().Before(i.ValidUntil)
}

// Holders returns the users that hold a group subject now.
func (s *Service) Holders(subject string) []string {
	s.gmu.RLock()
	ids := make([]string, 0, len(s.idents))
	for id := range s.idents {
		ids = append(ids, id)
	}
	s.gmu.RUnlock()
	var out []string
	for _, id := range ids {
		for _, g := range s.Groups(id) {
			if g == subject {
				out = append(out, id)
				break
			}
		}
	}
	return out
}

// KnownGroup is a group subject some linked user holds now (the picker of the
// binding form offers them).
type KnownGroup struct {
	Subject    string `json:"subject"`
	ProviderID string `json:"providerId"`
	Holders    int    `json:"holders"`
}

// Known lists the group subjects of valid identities, by subject.
func (s *Service) Known() []KnownGroup {
	s.gmu.RLock()
	ids := make([]ident, 0, len(s.idents))
	for _, i := range s.idents {
		ids = append(ids, i)
	}
	s.gmu.RUnlock()
	count := map[string]*KnownGroup{}
	for _, i := range ids {
		for _, g := range s.Groups(i.UserID) {
			k := count[g]
			if k == nil {
				k = &KnownGroup{Subject: g, ProviderID: i.ProviderID}
				count[g] = k
			}
			k.Holders++
		}
	}
	out := make([]KnownGroup, 0, len(count))
	for _, k := range count {
		out = append(out, *k)
	}
	sort.Slice(out, func(a, b int) bool { return out[a].Subject < out[b].Subject })
	return out
}

func sameSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	m := map[string]bool{}
	for _, x := range a {
		m[x] = true
	}
	for _, x := range b {
		if !m[x] {
			return false
		}
	}
	return true
}

func (s *Service) validFor(refreshable bool) time.Duration {
	if refreshable {
		return RefreshEvery + Grace
	}
	return RefreshEvery
}

// SaveLogin stores the identity read at a login: the groups, valid from now,
// and the refresh token (encrypted; "" = the provider gave none). It reports
// whether the user's groups changed (the caller then ends the user's other
// sessions).
func (s *Service) SaveLogin(userID, providerID string, groups []string, refresh string) (changed bool, err error) {
	l := s.userLock(userID)
	l.Lock()
	defer l.Unlock()
	s.gmu.RLock()
	old, had := s.idents[userID]
	s.gmu.RUnlock()
	before := s.Groups(userID)
	if groups == nil {
		groups = []string{}
	}
	now := s.Now()
	raw, _ := json.Marshal(groups)
	sealed := ""
	if refresh != "" {
		if sealed, err = s.box.Seal(refresh, refreshAAD(userID)); err != nil {
			return false, err
		}
	}
	refreshable := refresh != "" || (had && old.Refreshable)
	valid := now.Add(s.validFor(refreshable))
	if _, err := s.db.DB.Exec(`INSERT INTO identities(user_id,provider_id,groups,last_ok_at,valid_until,last_try_at,refresh_enc,refused) VALUES(?,?,?,?,?,'',?,0)
		ON CONFLICT(user_id) DO UPDATE SET provider_id=excluded.provider_id,groups=excluded.groups,last_ok_at=excluded.last_ok_at,valid_until=excluded.valid_until,last_try_at='',refused=0,
		refresh_enc=CASE WHEN excluded.refresh_enc!='' THEN excluded.refresh_enc ELSE identities.refresh_enc END`,
		userID, providerID, string(raw), store.Time(now), store.Time(valid), sealed); err != nil {
		return false, err
	}
	i := ident{UserID: userID, ProviderID: providerID, Groups: groups, LastOK: now, ValidUntil: valid, Refreshable: refreshable}
	s.gmu.Lock()
	s.idents[userID] = i
	s.gmu.Unlock()
	return !sameSet(before, s.Groups(userID)), nil
}

// ForgetUser drops the identity of a deleted user.
func (s *Service) ForgetUser(userID string) error {
	_, err := s.db.DB.Exec(`DELETE FROM identities WHERE user_id=?`, userID)
	s.gmu.Lock()
	delete(s.idents, userID) // the groups stop counting at once, whatever the database did
	s.gmu.Unlock()
	return err
}

// Refused says whether the provider ended this identity with a definitive answer (invalid_grant, left the guild)
// and the person has not logged in since: the lockout rule must not count it as an account that can log in.
func (s *Service) Refused(userID string) bool {
	s.gmu.RLock()
	defer s.gmu.RUnlock()
	return s.idents[userID].Refused
}

// Refreshable says whether a refresh token is stored for the user: the provider is asked again now and then, so
// a session can be long.
func (s *Service) Refreshable(userID string) bool {
	s.gmu.RLock()
	defer s.gmu.RUnlock()
	return s.idents[userID].Refreshable
}
