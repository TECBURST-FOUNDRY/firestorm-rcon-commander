// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package auth

import (
	"database/sql"
	"errors"
)

// LoginFacts are the attributes of an account that decide CanLogIn. The config apply evaluates the rule on the
// state it is about to write (local login switched, provider enabled or removed), which CanLogIn cannot do.
type LoginFacts struct {
	Exists      bool
	Disabled    bool
	HasPassword bool
	Provider    string // LocalProvider or a provider id
	Linked      bool   // a provider account with its external id
	BreakGlass  bool
	Refused     bool // the provider ended the identity
}

// LoginFactsOf reads the facts of an account.
func (s *Service) LoginFactsOf(id string) LoginFacts {
	f, _ := s.LoginFactsOfErr(id)
	return f
}

// LoginFactsOfErr is LoginFactsOf with the database error (the facts are then empty: the account cannot log in).
func (s *Service) LoginFactsOfErr(id string) (LoginFacts, error) {
	var disabled int
	var hash, provider, ext string
	if err := s.db.DB.QueryRow(`SELECT disabled,password_hash,provider,external_id FROM users WHERE id=?`, id).Scan(&disabled, &hash, &provider, &ext); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return LoginFacts{}, nil
		}
		return LoginFacts{}, err
	}
	bg, err := s.isBreakGlass(id)
	if err != nil {
		return LoginFacts{}, err
	}
	f := LoginFacts{Exists: true, Disabled: disabled != 0, HasPassword: hash != "", Provider: provider, Linked: ext != "", BreakGlass: bg}
	f.Refused = s.IdentityRefused != nil && s.IdentityRefused(id)
	return f, nil
}

// CanLogInUnder is CanLogIn for facts under a given state: whether local login is on and which providers are usable.
func (f LoginFacts) CanLogInUnder(localOff bool, providerUsable func(id string) bool) bool {
	if !f.Exists || f.Disabled {
		return false
	}
	if f.Provider == LocalProvider {
		return f.HasPassword && (!localOff || f.BreakGlass)
	}
	return f.Linked && providerUsable(f.Provider) && !f.Refused
}

// SetLocalLoginOffTx writes the local-login switch inside a transaction, and deletes the sessions of the local accounts
// but the break-glass one with it; AfterLocalLoginOff cancels their open streams once it is committed.
func (s *Service) SetLocalLoginOffTx(tx *sql.Tx, off bool) error {
	v := "0"
	if off {
		v = "1"
	}
	if _, err := tx.Exec(`INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, keyLocalOff, v); err != nil {
		return err
	}
	if off { // the sessions go with the switch: a failure later cannot leave them alive
		_, err := tx.Exec(`DELETE FROM auth_sessions WHERE user_id IN (`+localNotBreakGlass+`)`, keyBreakGlass)
		return err
	}
	return nil
}

// AfterLocalLoginOff ends the sessions of every local account but the break-glass one (as SetLocalLoginOff does).
func (s *Service) AfterLocalLoginOff() error {
	localMu.Lock()
	defer localMu.Unlock()
	rows, err := s.db.DB.Query(`SELECT id FROM users WHERE provider='local'`)
	if err != nil {
		return err
	}
	var all []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		all = append(all, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	var ids []string
	for _, id := range all {
		bg, err := s.isBreakGlass(id)
		if err != nil {
			return err
		}
		if !bg {
			ids = append(ids, id)
		}
	}
	return s.RevokeUsers(ids...)
}

// EndProviderSessions ends the sessions of the accounts of a provider.
func (s *Service) EndProviderSessions(providerID string) error {
	ids, err := s.ProviderUserIDs()
	if err != nil {
		return err
	}
	var mine []string
	for _, id := range ids {
		p, found, err := s.userProviderErr(id)
		if err != nil {
			return err
		}
		if found && p == providerID {
			mine = append(mine, id)
		}
	}
	return s.RevokeUsers(mine...)
}

// DisableProviderAccounts disables every enabled account of a provider that is deleted (their sessions end with
// it) and returns their names. On an error the names disabled so far come back with it.
func (s *Service) DisableProviderAccounts(providerID string) ([]string, error) {
	ids, err := s.ProviderUserIDs()
	if err != nil {
		return nil, err
	}
	var names []string
	for _, id := range ids {
		p, found, err := s.userProviderErr(id)
		if err != nil {
			return names, err
		}
		if !found || p != providerID {
			continue
		}
		u, ok, err := s.UserByIDErr(id)
		if err != nil {
			return names, err
		}
		if ok {
			// also an account that is disabled already: an earlier call may have failed after the flag, and
			// disabling again ends what is left (sessions, tokens, invites)
			if err := s.SetDisabled(id, true); err != nil {
				return names, err
			}
			if !u.Disabled {
				names = append(names, u.Username)
			}
		}
	}
	return names, nil
}
