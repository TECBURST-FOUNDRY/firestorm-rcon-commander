// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package auth

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
)

// Token limits: default life 90 days, longest 1 year.
const (
	TokenDefaultTTL = 90 * 24 * time.Hour
	TokenMaxTTL     = 365 * 24 * time.Hour
	// TokenPrefix starts every token secret (so scanners for leaked secrets can find them).
	TokenPrefix = "rct_"
	// MaxTokensPerOwner bounds the live tokens of one account (service tokens count as one owner "").
	MaxTokensPerOwner = 50
	MaxTokenName      = 64
	touchEvery        = time.Minute
)

// Errors of tokens.
var (
	ErrTokenName = errors.New("auth: invalid token name")
	ErrTokenTTL  = errors.New("auth: invalid token lifetime")
	ErrTokenCap  = errors.New("auth: too many tokens")
)

// Token is an API token (the secret is never stored, only its hash).
type Token struct {
	ID         string
	Name       string
	OwnerID    string // "" = service account token
	CreatedBy  string
	CreatedAt  time.Time
	ExpiresAt  time.Time
	RevokedAt  time.Time // zero = live
	LastUsedAt time.Time // zero = never
}

// Subject is the rbac subject of the token.
func (t Token) Subject() string { return "token:" + t.ID }

// Live says whether the token can still be used.
func (t Token) Live(now time.Time) bool { return t.RevokedAt.IsZero() && now.Before(t.ExpiresAt) }

const tokenCols = `id,name,owner_id,created_by,created_at,expires_at,COALESCE(revoked_at,''),last_used_at` //nolint:gosec // G101: names of columns

func scanToken(r interface{ Scan(...any) error }) (Token, error) {
	var t Token
	var c, e, rv, l string
	err := r.Scan(&t.ID, &t.Name, &t.OwnerID, &t.CreatedBy, &c, &e, &rv, &l)
	t.CreatedAt, t.ExpiresAt, t.RevokedAt, t.LastUsedAt = store.ParseTime(c), store.ParseTime(e), store.ParseTime(rv), store.ParseTime(l)
	return t, err
}

// CreateToken makes a token and returns its secret, which is shown once. ttl 0 is the default.
func (s *Service) CreateToken(name, ownerID, createdBy string, ttl time.Duration) (Token, string, error) {
	return s.createToken(name, ownerID, createdBy, ttl, nil)
}

// PasswordHashOf is the stored password hash of an account ("" for a provider account), for CreateTokenWhile.
func (s *Service) PasswordHashOf(userID string) (string, error) { return s.passwordHash(userID) }

// CreateTokenWhile is CreateToken for a person who is logged in: the token is made only while the session the request
// came with still exists and the password hash of that account (createdBy) is still hash. A password change, a reset
// by link or a reset by the host first ends the sessions of the account and only then its tokens, so a request whose
// session was ended in between cannot leave a token behind that the revocation had already passed (ErrInvalid); the
// hash covers a change that does not end sessions.
func (s *Service) CreateTokenWhile(name, ownerID, createdBy string, ttl time.Duration, session, hash string) (Token, string, error) {
	return s.createToken(name, ownerID, createdBy, ttl, &whileSession{hashToken(session), hash})
}

// whileSession is the condition of CreateTokenWhile: the session (by its token hash) and the password hash.
type whileSession struct{ session, hash string }

func (s *Service) createToken(name, ownerID, createdBy string, ttl time.Duration, while *whileSession) (Token, string, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > MaxTokenName || !validDisplayName(name) {
		return Token{}, "", ErrTokenName
	}
	if ttl == 0 {
		ttl = TokenDefaultTTL
	}
	if ttl < time.Hour || ttl > TokenMaxTTL {
		return Token{}, "", ErrTokenTTL
	}
	var n int
	if err := s.db.DB.QueryRow(`SELECT COUNT(*) FROM api_tokens WHERE owner_id=? AND revoked_at IS NULL AND expires_at>?`, ownerID, store.Time(s.Now())).Scan(&n); err != nil {
		return Token{}, "", err
	}
	if n >= MaxTokensPerOwner {
		return Token{}, "", ErrTokenCap
	}
	id, err := randomString(6)
	if err != nil {
		return Token{}, "", err
	}
	id = "t_" + id
	secret, err := randomString(32)
	if err != nil {
		return Token{}, "", err
	}
	secret = TokenPrefix + secret
	now := s.Now()
	t := Token{ID: id, Name: name, OwnerID: ownerID, CreatedBy: createdBy, CreatedAt: now, ExpiresAt: now.Add(ttl)}
	q := `INSERT INTO api_tokens(id,name,owner_id,created_by,token_hash,created_at,expires_at) VALUES(?,?,?,?,?,?,?)`
	args := []any{t.ID, t.Name, t.OwnerID, t.CreatedBy, hashToken(secret), store.Time(t.CreatedAt), store.Time(t.ExpiresAt)}
	if while != nil {
		q = `INSERT INTO api_tokens(id,name,owner_id,created_by,token_hash,created_at,expires_at)
			SELECT CAST(? AS TEXT), CAST(? AS TEXT), CAST(? AS TEXT), CAST(? AS TEXT), CAST(? AS TEXT), CAST(? AS TEXT), CAST(? AS TEXT)
			WHERE EXISTS (SELECT 1 FROM users WHERE id=? AND password_hash=? AND disabled=0)
			AND EXISTS (SELECT 1 FROM auth_sessions WHERE token_hash=? AND user_id=? AND expires_at>?)`
		args = append(args, createdBy, while.hash, while.session, createdBy, store.Time(s.Now()))
	}
	res, err := s.db.DB.Exec(q, args...)
	if err != nil {
		return Token{}, "", err
	}
	if n, err := res.RowsAffected(); err == nil && n != 1 {
		return Token{}, "", ErrInvalid
	}
	return t, secret, nil
}

// TokenOf finds the live token of a secret: not revoked, not expired, and its owner (if any) exists and is enabled.
// It writes the last-used time at most once a minute. The error is the database not answering (the request is
// refused with 503, not as "unknown token").
func (s *Service) TokenOf(secret string) (Token, bool, error) {
	if !strings.HasPrefix(secret, TokenPrefix) || len(secret) > 128 {
		return Token{}, false, nil
	}
	t, err := scanToken(s.db.DB.QueryRow(`SELECT `+tokenCols+` FROM api_tokens WHERE token_hash=?`, hashToken(secret)))
	if errors.Is(err, sql.ErrNoRows) {
		return Token{}, false, nil
	}
	if err != nil {
		return Token{}, false, err
	}
	if !t.Live(s.Now()) {
		return Token{}, false, nil
	}
	if ok, err := s.TokenUsable(t); err != nil || !ok {
		return Token{}, false, err
	}
	if s.Now().Sub(t.LastUsedAt) >= touchEvery {
		_, _ = s.db.DB.Exec(`UPDATE api_tokens SET last_used_at=? WHERE id=?`, store.Time(s.Now()), t.ID) // shown in the token list only
	}
	return t, true, nil
}

// TokenByID returns a token (live or not); found false: there is none; err: the database did not answer.
func (s *Service) TokenByID(id string) (Token, bool, error) {
	t, err := scanToken(s.db.DB.QueryRow(`SELECT `+tokenCols+` FROM api_tokens WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Token{}, false, nil
	}
	return t, err == nil, err
}

// Tokens lists tokens: those of one owner ("" = service tokens), or all of them.
func (s *Service) Tokens(ownerID string, all bool) ([]Token, error) {
	q := `SELECT ` + tokenCols + ` FROM api_tokens WHERE owner_id=? ORDER BY created_at DESC`
	args := []any{ownerID}
	if all {
		q, args = `SELECT `+tokenCols+` FROM api_tokens ORDER BY created_at DESC`, nil
	}
	rows, err := s.db.DB.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Token
	for rows.Next() {
		t, err := scanToken(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// RevokeToken revokes a token, removes its bindings (the same transaction: a recovery command line has no API
// server that would do it, and a token that no longer lives must not hold a role) and ends its open streams; false
// if it is unknown or revoked already. An error means the token may still be live.
func (s *Service) RevokeToken(id string) (bool, error) {
	tx, err := s.db.DB.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE api_tokens SET revoked_at=? WHERE id=? AND revoked_at IS NULL`, store.Time(s.Now()), id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if n == 1 {
		if _, err := tx.Exec(`DELETE FROM bindings WHERE subject=?`, "token:"+id); err != nil {
			return false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	if n == 1 {
		return true, s.RevokeUsers("token:" + id)
	}
	return false, nil
}

// RevokeTokensOf revokes every live token of an owner and returns the ids it revoked. On an error some tokens may
// still be live: the ids revoked so far come back with it.
func (s *Service) RevokeTokensOf(ownerID string) ([]string, error) {
	toks, err := s.Tokens(ownerID, false)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, t := range toks {
		if !t.RevokedAt.IsZero() {
			continue
		}
		ok, err := s.RevokeToken(t.ID)
		if ok {
			ids = append(ids, t.ID)
		}
		if err != nil {
			return ids, err
		}
	}
	return ids, nil
}

// WatchToken is Watch for a token: the context ends when the token expires, is revoked, or when the owner's or the
// token's own access changes (RevokeUsers with either id).
func (s *Service) WatchToken(parent context.Context, t Token) (context.Context, func()) {
	ctx, cancel := context.WithCancel(parent)
	w := &watcher{cancel: cancel, user: "token:" + t.ID, owner: t.OwnerID}
	h := "token:" + t.ID
	s.wmu.Lock()
	if s.watchers[h] == nil {
		s.watchers[h] = map[*watcher]struct{}{}
	}
	s.watchers[h][w] = struct{}{}
	s.wmu.Unlock()
	timer := time.AfterFunc(max(time.Until(t.ExpiresAt), 0), cancel)
	return ctx, func() {
		timer.Stop()
		s.wmu.Lock()
		delete(s.watchers[h], w)
		if len(s.watchers[h]) == 0 {
			delete(s.watchers, h)
		}
		s.wmu.Unlock()
		cancel()
	}
}

// TokenUsable says whether a live token may act now: a service token always may; a user's token only while its owner
// could log in (not disabled, a provider that is usable, local login on or the break-glass account, no identity the
// provider refused) and, if a role of the owner requires a second factor, has one. The same rule as a session.
func (s *Service) TokenUsable(t Token) (bool, error) {
	if t.OwnerID == "" {
		return true, nil
	}
	if ok, err := s.CanLogInErr(t.OwnerID); err != nil || !ok {
		return false, err
	}
	if s.TwoFactorRequired == nil {
		return true, nil
	}
	req, err := s.TwoFactorRequired(t.OwnerID)
	if err != nil || !req {
		return !req && err == nil, err
	}
	has, err := s.HasSecondFactorErr(t.OwnerID)
	return has, err
}

// revokeTokensOfOwner revokes an owner's tokens and tells the wiring (which removes their bindings).
func (s *Service) revokeTokensOfOwner(ownerID string) error {
	_, err := s.revokeTokensOfOwnerN(ownerID)
	return err
}

// revokeTokensOfOwnerN is revokeTokensOfOwner that also says how many tokens it revoked.
func (s *Service) revokeTokensOfOwnerN(ownerID string) (int, error) {
	ids, err := s.RevokeTokensOf(ownerID)
	if len(ids) > 0 && s.OnTokensRevoked != nil {
		s.OnTokensRevoked(ids)
	}
	return len(ids), err
}
