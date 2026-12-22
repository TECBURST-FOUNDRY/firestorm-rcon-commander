// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package auth

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
)

// InviteTTL is how long an invite link works.
const InviteTTL = 7 * 24 * time.Hour

// ErrInviteInvalid is every reason an invite does not work (unknown, used,
// expired, revoked, user disabled or gone, malformed): one answer, so a caller
// learns nothing about which accounts or tokens exist.
var ErrInviteInvalid = errors.New("auth: invite invalid")

// tokenLen is the length of a token: 32 random bytes in base64url.
const tokenLen = 43

// Invite is a pending or used invite (never the token).
type Invite struct {
	ID        int64
	UserID    string
	CreatedBy string // name, for display
	// CreatedByID is the account whose authority the invite carries; accepting
	// it needs that authority again (see InviteGate). Empty: unknown.
	CreatedByID string
	CreatedAt   time.Time
	ExpiresAt   time.Time
}

func wellFormed(token string) bool {
	if len(token) != tokenLen {
		return false
	}
	for _, c := range token {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

// CreateInvite makes a fresh invite link token for a user (a new account
// without password, or an existing one: a password reset) and revokes the
// pending ones. The token is returned once; only its hash is stored.
func (s *Service) CreateInvite(userID string, creator User) (string, Invite, error) {
	if _, ok, err := s.UserByIDErr(userID); err != nil {
		return "", Invite{}, err
	} else if !ok {
		return "", Invite{}, ErrUsername
	}
	if p, found, err := s.userProviderErr(userID); err != nil {
		return "", Invite{}, err
	} else if !found || p != LocalProvider {
		return "", Invite{}, ErrProviderUser
	}
	tok, err := randomString(32)
	if err != nil {
		return "", Invite{}, err
	}
	now := s.Now()
	inv := Invite{UserID: userID, CreatedBy: creator.Username, CreatedByID: creator.ID, CreatedAt: now.UTC().Truncate(time.Second), ExpiresAt: now.Add(InviteTTL).UTC().Truncate(time.Second)}
	tx, err := s.db.DB.Begin()
	if err != nil {
		return "", Invite{}, err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE invites SET revoked_at=? WHERE user_id=? AND used_at IS NULL AND revoked_at IS NULL`, store.Time(now), userID); err != nil {
		return "", Invite{}, err
	}
	inv.ID, err = store.InsertID(tx, `INSERT INTO invites(user_id,token_hash,created_by,created_by_id,created_at,expires_at) VALUES(?,?,?,?,?,?)`,
		userID, hashToken(tok), creator.Username, creator.ID, store.Time(inv.CreatedAt), store.Time(inv.ExpiresAt))
	if err != nil {
		return "", Invite{}, err
	}
	return tok, inv, tx.Commit()
}

// HostInviteBy is the creator name of an invite the host made (-reset-password). It is no valid username, so no
// account can carry it; the invite gate of the API lets such an invite pass without asking a creator's authority:
// the operator on the machine is the authority.
const HostInviteBy = "command line"

// HostPasswordReset is the command line's reset of a local account's password: a fresh invite (one-time link) for it,
// made by the host, the end of the old password (it is replaced by a hash nobody knows) and of the account's sessions
// and API tokens now (the old password may be known to someone else). It sets no password and returns none. A disabled account and one that could not use a password (local login off
// and not the break-glass account) are refused with ErrAccountDisabled and ErrNoPasswordLogin, a provider account
// with ErrProviderUser, before anything changes.
func (s *Service) HostPasswordReset(userID string) (string, Invite, error) {
	u, ok, err := s.UserByIDErr(userID)
	if err != nil {
		return "", Invite{}, err
	}
	if !ok {
		return "", Invite{}, ErrUsername
	}
	if p, found, err := s.userProviderErr(userID); err != nil {
		return "", Invite{}, err
	} else if !found || p != LocalProvider {
		return "", Invite{}, ErrProviderUser
	}
	if u.Disabled {
		return "", Invite{}, ErrAccountDisabled
	}
	if allowed, err := s.localAllowed(userID); err != nil {
		return "", Invite{}, err
	} else if !allowed {
		return "", Invite{}, ErrNoPasswordLogin
	}
	// the old password stops now, not when the link is used: whoever knows it must not get in meanwhile. It goes
	// before the link is made: if this step fails the person has no link yet and the command can be run again
	if err := s.discardPassword(userID); err != nil {
		return "", Invite{}, err
	}
	tok, inv, err := s.CreateInvite(userID, User{Username: HostInviteBy})
	if err != nil {
		return "", Invite{}, err
	}
	if err := s.RevokeUsers(userID); err != nil {
		return "", Invite{}, err
	}
	if err := s.revokeTokensOfOwner(userID); err != nil {
		return "", Invite{}, err
	}
	return tok, inv, nil
}

// discardPassword replaces the password hash of an account with the bcrypt hash of a random value that is thrown
// away: no password opens the account until a reset link sets one. It also ends the login by passkey alone: the
// passkey stays as a second factor, but it no longer opens the account without the password (whoever holds a
// passkey of this account may be the reason for the reset; -reset-two-factor removes the passkeys).
// A new hash is never empty (an empty one reads as "an account without a password"). The other way round, an
// account that never had a password keeps its empty hash: a hash of a thrown-away value would make it count as
// somebody who can log in, and the last working administrator could then disable itself.
func (s *Service) discardPassword(userID string) error {
	pw, err := randomString(32)
	if err != nil {
		return err
	}
	h, err := bcrypt.GenerateFromPassword([]byte(pw), s.Cost)
	if err != nil {
		return err
	}
	res, err := s.db.DB.Exec(`UPDATE users SET password_hash=CASE WHEN password_hash='' THEN '' ELSE CAST(? AS TEXT) END, passkey_login=0 WHERE id=? AND provider=?`, string(h), userID, LocalProvider)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err == nil && n != 1 {
		return ErrUsername
	}
	return nil
}

// RevokeInvites revokes every pending invite of a user.
func (s *Service) RevokeInvites(userID string) error {
	_, err := s.db.DB.Exec(`UPDATE invites SET revoked_at=? WHERE user_id=? AND used_at IS NULL AND revoked_at IS NULL`, store.Time(s.Now()), userID)
	return err
}

// RevokeInvitesOnGrow revokes the pending invites of a user whose access grew: a link made for less access must not
// open more. The link of the command line (-reset-password) stays: it carries no creator's authority but the host's,
// and it is the way back in for whoever runs the machine, whatever the account holds by then.
func (s *Service) RevokeInvitesOnGrow(userID string) error {
	_, err := s.db.DB.Exec(`UPDATE invites SET revoked_at=? WHERE user_id=? AND used_at IS NULL AND revoked_at IS NULL AND NOT (created_by_id='' AND created_by=?)`,
		store.Time(s.Now()), userID, HostInviteBy)
	return err
}

// RevokeInvitesBy revokes every pending invite an account made (it was
// disabled or deleted, or lost the right to make them).
func (s *Service) RevokeInvitesBy(creatorID string) error {
	_, err := s.db.DB.Exec(`UPDATE invites SET revoked_at=? WHERE created_by_id=? AND used_at IS NULL AND revoked_at IS NULL`, store.Time(s.Now()), creatorID)
	return err
}

func (s *Service) pendingInvites() (map[string]Invite, error) {
	rows, err := s.db.DB.Query(`SELECT id,user_id,created_by,created_by_id,created_at,expires_at FROM invites
		WHERE used_at IS NULL AND revoked_at IS NULL AND expires_at>? ORDER BY id`, store.Time(s.Now()))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]Invite{}
	for rows.Next() {
		var i Invite
		var c, e string
		if err := rows.Scan(&i.ID, &i.UserID, &i.CreatedBy, &i.CreatedByID, &c, &e); err != nil {
			return nil, err
		}
		i.CreatedAt, i.ExpiresAt = store.ParseTime(c), store.ParseTime(e)
		out[i.UserID] = i
	}
	return out, rows.Err()
}

// findInvite returns the live invite of a token and its user. The stored hash
// is compared in constant time (also when nothing was found, against a dummy),
// so the answer's timing says nothing about the table.
func (s *Service) findInvite(token string) (User, Invite, error) {
	if !wellFormed(token) {
		return User{}, Invite{}, ErrInviteInvalid
	}
	h := hashToken(token)
	var inv Invite
	var stored, c, e string
	var used, revoked *string
	err := s.db.DB.QueryRow(`SELECT id,user_id,token_hash,created_by,created_by_id,created_at,expires_at,used_at,revoked_at FROM invites WHERE token_hash=?`, h).
		Scan(&inv.ID, &inv.UserID, &stored, &inv.CreatedBy, &inv.CreatedByID, &c, &e, &used, &revoked)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) { // the database did not answer: that is no verdict on the invite
			return User{}, Invite{}, err
		}
		stored = hashToken("no such invite")
	}
	if !ConstantTimeEqual(stored, h) || err != nil {
		return User{}, Invite{}, ErrInviteInvalid
	}
	inv.CreatedAt, inv.ExpiresAt = store.ParseTime(c), store.ParseTime(e)
	if used != nil || revoked != nil || !inv.ExpiresAt.After(s.Now()) {
		return User{}, Invite{}, ErrInviteInvalid
	}
	u, ok, err := s.UserByIDErr(inv.UserID)
	if err != nil {
		return User{}, Invite{}, err
	}
	if !ok || u.Disabled {
		return User{}, Invite{}, ErrInviteInvalid
	}
	// an invite sets a password: not for a provider account, and not while
	// local login is off (the account could not use it)
	p, found, err := s.userProviderErr(u.ID)
	if err != nil {
		return User{}, Invite{}, err
	}
	allowed, err := s.localAllowed(u.ID)
	if err != nil {
		return User{}, Invite{}, err
	}
	if !found || p != LocalProvider || !allowed {
		return User{}, Invite{}, ErrInviteInvalid
	}
	return u, inv, nil
}

// InviteGate decides whether an invite may still be used: it re-checks the
// authority of the invite's creator (the auth package does not know roles). It
// returns false for "no" (the caller then reports ErrInviteInvalid) and a
// release function that is called when the use is over, so the gate can hold a
// lock across the check and the write. nil: no check.
type InviteGate func(inv Invite, u User) (release func(), ok bool)

func (g InviteGate) open(inv Invite, u User) (func(), bool) {
	if g == nil {
		return func() {}, true
	}
	return g(inv, u)
}

// LookupInvite checks a token without using it.
func (s *Service) LookupInvite(token string, gate InviteGate) (User, Invite, error) {
	u, inv, err := s.findInvite(token)
	if err != nil {
		return u, inv, err
	}
	release, ok := gate.open(inv, u)
	if !ok {
		return User{}, Invite{}, ErrInviteInvalid
	}
	release()
	return u, inv, nil
}

// AcceptInvite sets the user's password (the rules of a changed password),
// uses the invite up, ends the user's other sessions and logs the user in. The
// gate is held from its check until the invite is used.
func (s *Service) AcceptInvite(ctx context.Context, token, password string, gate InviteGate) (LoginResult, error) {
	var res LoginResult
	u, inv, err := s.findInvite(token)
	if err != nil {
		return res, err
	}
	if err := ValidatePassword(password); err != nil {
		return res, err
	}
	hash, err := s.hashPassword(ctx, password)
	if err != nil {
		return res, err
	}
	release, ok := gate.open(inv, u)
	if !ok {
		return res, ErrInviteInvalid
	}
	defer release()
	now := store.Time(s.Now())
	tx, err := s.db.DB.Begin()
	if err != nil {
		return res, err
	}
	defer tx.Rollback()
	// the claim comes first: it is the write that decides between parallel accepts
	r, err := tx.Exec(`UPDATE invites SET used_at=? WHERE id=? AND used_at IS NULL AND revoked_at IS NULL AND expires_at>?`, now, inv.ID, now)
	if err != nil {
		return res, err
	}
	if n, _ := r.RowsAffected(); n != 1 {
		return res, ErrInviteInvalid
	}
	r, err = tx.Exec(`UPDATE users SET password_hash=? WHERE id=? AND disabled=0`, hash, u.ID)
	if err != nil {
		return res, err
	}
	if n, _ := r.RowsAffected(); n != 1 {
		return res, ErrInviteInvalid
	}
	if _, err := tx.Exec(`UPDATE invites SET revoked_at=? WHERE user_id=? AND used_at IS NULL AND revoked_at IS NULL`, now, u.ID); err != nil {
		return res, err
	}
	if err := tx.Commit(); err != nil {
		return res, err
	}
	revokeErr := s.RevokeUsers(u.ID) // a reset ends the sessions and tokens that knew the old password
	if err := s.revokeTokensOfOwner(u.ID); err != nil && revokeErr == nil {
		revokeErr = err
	}
	s.clearInitialPassword(u)
	if revokeErr != nil { // the password is reset but an old session may still live: no new login on top of that
		return res, revokeErr
	}
	has, err := s.HasSecondFactorErr(u.ID)
	if err != nil {
		return res, err
	}
	if has {
		// a reset of the password must not skip the second factor: no session, the person logs in
		return LoginResult{User: u}, nil
	}
	return s.startSession(u, hash, SessionTTL)
}
