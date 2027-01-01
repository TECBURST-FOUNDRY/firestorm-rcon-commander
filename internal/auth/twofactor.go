// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package auth

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/boundedmap"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/mfa"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
)

// MFAKeyFile is the key file of the second-factor secrets (separate from the identifier key and the provider key).
const MFAKeyFile = "mfa-secret-key"

// Errors of the second factor.
var (
	ErrNoTicket    = errors.New("auth: no pending login")
	ErrTOTPActive  = errors.New("auth: totp is already active")
	ErrNoTOTP      = errors.New("auth: no totp enrolment")
	ErrBadCode     = errors.New("auth: wrong code")
	ErrNoFactor    = errors.New("auth: no second factor")
	ErrTooManyKeys = errors.New("auth: too many passkeys")
)

// Times and limits of the second step.
const (
	// PendingTTL is how long the half-logged-in state lasts after the password step.
	PendingTTL = 5 * time.Minute
	// FreshTTL is how long a strong check (password with no factor, or a second factor) counts for sensitive changes.
	FreshTTL = 5 * time.Minute
	// EnrolTTL is the longest an enrolment-only session lasts.
	EnrolTTL = time.Hour
	// MaxPasskeys per account.
	MaxPasskeys = 10
	maxPending  = 4096
	// MaxPendingPerClient is the most second-step tickets one client holds at a time.
	MaxPendingPerClient = 20
	pendingTries        = 5
)

// Session stages.
const (
	StageFull  = "full"
	StageEnrol = "enrol"
)

type pendingLogin struct {
	userID, username, client string
	hash                     string // the password hash the first step compared (Done needs the account to still have it)
	tries                    int
	aux                      any
}

// sessionDeadline is a second-step ticket's table, locked by Service.pmu.
type pendingTable = boundedmap.Map[pendingLogin]

// hasTOTP says whether the account has a confirmed TOTP. A database that does not answer is an error, never "no":
// "no" would let a login skip the second step.
func (s *Service) hasTOTP(userID string) (bool, error) {
	var n int
	switch err := s.db.DB.QueryRow(`SELECT confirmed FROM totp WHERE user_id=?`, userID).Scan(&n); {
	case err == nil:
		return n == 1, nil
	case errors.Is(err, sql.ErrNoRows):
		return false, nil
	default:
		return false, err
	}
}

// Factors says what a user has enrolled.
type Factors struct {
	TOTP         bool
	Passkeys     int
	Recovery     int // unused recovery codes
	PasskeyLogin bool
}

// FactorsOf reports the enrolled second factors of a user. An error means the database did not answer: nothing
// can be said about the factors.
func (s *Service) FactorsOf(userID string) (Factors, error) {
	var f Factors
	var err error
	if f.TOTP, err = s.hasTOTP(userID); err != nil {
		return Factors{}, err
	}
	if err := s.db.DB.QueryRow(`SELECT COUNT(*) FROM passkeys WHERE user_id=?`, userID).Scan(&f.Passkeys); err != nil {
		return Factors{}, err
	}
	if err := s.db.DB.QueryRow(`SELECT COUNT(*) FROM recovery_codes WHERE user_id=? AND used_at IS NULL`, userID).Scan(&f.Recovery); err != nil {
		return Factors{}, err
	}
	var pl int
	if err := s.db.DB.QueryRow(`SELECT passkey_login FROM users WHERE id=?`, userID).Scan(&pl); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return Factors{}, err
	}
	f.PasskeyLogin = pl == 1
	return f, nil
}

// HasSecondFactorErr says whether the account has a confirmed TOTP or a passkey; an error means the database did
// not answer (a login must then stop: the answer "no" would let it skip the second step).
func (s *Service) HasSecondFactorErr(userID string) (bool, error) {
	if has, err := s.hasTOTP(userID); err != nil || has {
		return has, err
	}
	var n int
	if err := s.db.DB.QueryRow(`SELECT COUNT(*) FROM passkeys WHERE user_id=?`, userID).Scan(&n); err != nil {
		return false, err
	}
	return n > 0, nil
}

// HasSecondFactor is HasSecondFactorErr for display and for checks where "yes" is the careful answer: when the
// database does not answer it says true (the account is treated as protected).
func (s *Service) HasSecondFactor(userID string) bool {
	has, err := s.HasSecondFactorErr(userID)
	return has || err != nil
}

// ---- TOTP ----

// BeginTOTP starts the enrolment: a new random secret, kept encrypted and unconfirmed (it replaces an earlier
// unconfirmed one). It returns the secret in base32 and the otpauth address. A confirmed TOTP must be removed first.
func (s *Service) BeginTOTP(userID, account, issuer string) (secret, uri string, err error) {
	if active, err := s.hasTOTP(userID); err != nil {
		return "", "", err
	} else if active {
		return "", "", ErrTOTPActive
	}
	raw := mfa.NewSecret()
	enc, err := s.mfaBox.Seal(string(raw), totpAAD(userID))
	if err != nil {
		return "", "", err
	}
	if _, err := s.db.DB.Exec(`INSERT INTO totp(user_id,secret_enc,confirmed,last_step,created_at) VALUES(?,?,0,0,?)
		ON CONFLICT(user_id) DO UPDATE SET secret_enc=excluded.secret_enc, last_step=0, created_at=excluded.created_at WHERE totp.confirmed=0`,
		userID, enc, store.Time(s.Now())); err != nil {
		return "", "", err
	}
	return mfa.Base32(raw), mfa.URI(issuer, account, raw), nil
}

func totpAAD(userID string) string { return "totp:" + userID + ":secret" }

// totpSecret returns the secret of the account's TOTP; ok false: there is none (or it cannot be opened), err: the
// database did not answer.
func (s *Service) totpSecret(userID string, confirmed int) (secret []byte, last int64, ok bool, err error) {
	var enc string
	if err := s.db.DB.QueryRow(`SELECT secret_enc,last_step FROM totp WHERE user_id=? AND confirmed=?`, userID, confirmed).Scan(&enc, &last); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, 0, false, nil
		}
		return nil, 0, false, err
	}
	p, err := s.mfaBox.Open(enc, totpAAD(userID))
	if err != nil {
		return nil, 0, false, nil //nolint:nilerr // says "cannot be opened", err is kept for the database (see above)
	}
	return []byte(p), last, true, nil
}

// ConfirmTOTP activates the enrolment when the code from the authenticator app is right.
func (s *Service) ConfirmTOTP(userID, code string) error {
	secret, _, ok, err := s.totpSecret(userID, 0)
	if err != nil {
		return err
	}
	if !ok {
		return ErrNoTOTP
	}
	step, ok := mfa.Match(secret, code, s.Now(), 0)
	if !ok {
		return ErrBadCode
	}
	res, err := s.db.DB.Exec(`UPDATE totp SET confirmed=1, last_step=? WHERE user_id=? AND confirmed=0`, step, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrNoTOTP
	}
	s.clearSecondLock(userID) // the wrong answers so far were guesses at an earlier secret
	return nil
}

// checkTOTP verifies a code of a confirmed TOTP and uses its time step up in one atomic update, so a code works
// once, even when two requests carry it at the same moment.
// The error is the database not answering: that is not a wrong code and is not counted as one.
func (s *Service) checkTOTP(userID, code string) (bool, error) {
	secret, last, ok, err := s.totpSecret(userID, 1)
	if err != nil || !ok {
		return false, err
	}
	step, ok := mfa.Match(secret, code, s.Now(), last)
	if !ok {
		return false, nil
	}
	res, err := s.db.DB.Exec(`UPDATE totp SET last_step=? WHERE user_id=? AND confirmed=1 AND last_step<?`, step, userID, step)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// RemoveTOTP deletes the TOTP (confirmed or not).
func (s *Service) RemoveTOTP(userID string) error {
	_, err := s.db.DB.Exec(`DELETE FROM totp WHERE user_id=?`, userID)
	return err
}

// ---- recovery codes ----

func (s *Service) recoveryKey() []byte { return s.mfaKey }

// NewRecoveryCodes replaces the recovery codes of the account with ten new ones and returns them (shown once, only
// keyed hashes are stored).
func (s *Service) NewRecoveryCodes(userID string) ([]string, error) {
	codes := mfa.NewRecoveryCodes()
	tx, err := s.db.DB.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM recovery_codes WHERE user_id=?`, userID); err != nil {
		return nil, err
	}
	for _, c := range codes {
		if _, err := tx.Exec(`INSERT INTO recovery_codes(user_id,code_hash,created_at) VALUES(?,?,?)`, userID, mfa.HashCode(s.recoveryKey(), c), store.Time(s.Now())); err != nil {
			return nil, err
		}
	}
	return codes, tx.Commit()
}

// useRecovery spends a recovery code: one atomic update that matches an unused code.
func (s *Service) useRecovery(userID, code string) (bool, error) {
	c := mfa.NormalizeRecovery(code)
	if c == "" {
		return false, nil
	}
	res, err := s.db.DB.Exec(`UPDATE recovery_codes SET used_at=? WHERE user_id=? AND code_hash=? AND used_at IS NULL`,
		store.Time(s.Now()), userID, mfa.HashCode(s.recoveryKey(), c))
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// ---- passkey storage (the ceremonies are in internal/passkey) ----

// PasskeyRow is a stored passkey.
type PasskeyRow struct {
	ID           int64
	Name         string
	CredentialID string
	Credential   string // JSON of the credential
	CreatedAt    time.Time
	LastUsedAt   time.Time // zero = never
}

// AddPasskey stores a passkey for the account (at most MaxPasskeys).
func (s *Service) AddPasskey(userID, name, credID, credJSON string) (int64, error) {
	var n int
	if err := s.db.DB.QueryRow(`SELECT COUNT(*) FROM passkeys WHERE user_id=?`, userID).Scan(&n); err != nil {
		return 0, err
	}
	if n >= MaxPasskeys {
		return 0, ErrTooManyKeys
	}
	return store.InsertID(s.db.DB, `INSERT INTO passkeys(user_id,name,credential_id,credential,created_at) VALUES(?,?,?,?,?)`,
		userID, name, credID, credJSON, store.Time(s.Now()))
}

func scanPasskey(r interface{ Scan(...any) error }) (PasskeyRow, error) {
	var p PasskeyRow
	var c, l string
	err := r.Scan(&p.ID, &p.Name, &p.CredentialID, &p.Credential, &c, &l)
	p.CreatedAt, p.LastUsedAt = store.ParseTime(c), store.ParseTime(l)
	return p, err
}

const passkeyCols = `id,name,credential_id,credential,created_at,last_used_at` //nolint:gosec // G101: names of columns

// Passkeys lists the passkeys of an account; a database that does not answer is an error, not an empty list (the
// login with a passkey builds its challenge from this list).
func (s *Service) Passkeys(userID string) ([]PasskeyRow, error) {
	rows, err := s.db.DB.Query(`SELECT `+passkeyCols+` FROM passkeys WHERE user_id=? ORDER BY id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PasskeyRow
	for rows.Next() {
		p, err := scanPasskey(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// PasskeyOwner returns the account a credential id belongs to (found false: there is none; err: the database did
// not answer).
func (s *Service) PasskeyOwner(credID string) (uid string, found bool, err error) {
	err = s.db.DB.QueryRow(`SELECT user_id FROM passkeys WHERE credential_id=?`, credID).Scan(&uid)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return uid, err == nil, err
}

// SavePasskeyUse stores the credential after a login (the new sign counter) and the time of use.
func (s *Service) SavePasskeyUse(userID, credID, credJSON string) error {
	_, err := s.db.DB.Exec(`UPDATE passkeys SET credential=?, last_used_at=? WHERE user_id=? AND credential_id=?`, credJSON, store.Time(s.Now()), userID, credID)
	return err
}

// RenamePasskey renames one of the account's passkeys.
func (s *Service) RenamePasskey(userID string, id int64, name string) (bool, error) {
	res, err := s.db.DB.Exec(`UPDATE passkeys SET name=? WHERE user_id=? AND id=?`, name, userID, id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// RemovePasskey deletes one of the account's passkeys; the last one takes passwordless login with it.
func (s *Service) RemovePasskey(userID string, id int64) (bool, error) {
	tx, err := s.db.DB.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`DELETE FROM passkeys WHERE user_id=? AND id=?`, userID, id)
	if err != nil {
		return false, err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return false, err
	}
	if _, err := tx.Exec(`UPDATE users SET passkey_login=0 WHERE id=? AND NOT EXISTS (SELECT 1 FROM passkeys WHERE user_id=?)`, userID, userID); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

// SetPasskeyLogin allows or forbids signing in with a passkey alone (needs at least one passkey to switch on).
func (s *Service) SetPasskeyLogin(userID string, on bool) error {
	if on {
		keys, err := s.Passkeys(userID)
		if err != nil {
			return err
		}
		if len(keys) == 0 {
			return ErrNoFactor
		}
	}
	_, err := s.db.DB.Exec(`UPDATE users SET passkey_login=? WHERE id=?`, boolInt(on), userID)
	return err
}

// ResetTwoFactor removes every second factor of an account (admin reset, or the operator's command line) and ends
// its sessions, streams and API tokens: whoever held the old factors may have made a token.
func (s *Service) ResetTwoFactor(userID string) error {
	tx, err := s.db.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, q := range []string{`DELETE FROM totp WHERE user_id=?`, `DELETE FROM recovery_codes WHERE user_id=?`, `DELETE FROM passkeys WHERE user_id=?`, `UPDATE users SET passkey_login=0 WHERE id=?`} {
		if _, err := tx.Exec(q, userID); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.clearSecondLock(userID)
	if err := s.RevokeUsers(userID); err != nil {
		return err
	}
	return s.revokeTokensOfOwner(userID)
}

// ---- the second step of a login ----

func (s *Service) newPending(userID, username, hash, client string) string {
	id, _ := randomString(32)
	s.pmu.Lock()
	defer s.pmu.Unlock()
	now, cl := s.Now(), ClientKey(client)
	live := s.pendingBy[cl][:0:0]
	for _, old := range s.pendingBy[cl] {
		if _, ok := s.pending.Get(old, now); ok {
			live = append(live, old)
		}
	}
	if len(live) >= MaxPendingPerClient { // this client's oldest goes, nobody else's
		s.pending.Delete(live[0])
		live = live[1:]
	}
	if len(s.pendingBy) > 2*maxPending { // forget clients with no live ticket
		for c, l := range s.pendingBy {
			if c != cl && (len(l) == 0 || func() bool { _, ok := s.pending.Get(l[len(l)-1], now); return !ok }()) {
				delete(s.pendingBy, c)
			}
		}
	}
	s.pendingBy[cl] = append(live, id)
	*s.pending.Put(id, now) = pendingLogin{userID: userID, username: username, hash: hash, client: cl}
	return id
}

// PendingUser returns the account of a ticket for this client, without counting anything (a passkey ceremony begins
// with it).
func (s *Service) PendingUser(ticket, client string) (User, bool) {
	s.pmu.Lock()
	p, ok := s.pending.Get(ticket, s.Now())
	var pl pendingLogin
	if ok {
		pl = *p
	}
	s.pmu.Unlock()
	if !ok || pl.client != ClientKey(client) {
		return User{}, false
	}
	return s.UserByID(pl.userID)
}

// SetPendingAux keeps a value (the state of a passkey ceremony) with the ticket; TakePendingAux returns it once.
func (s *Service) SetPendingAux(ticket string, v any) {
	s.pmu.Lock()
	if p, ok := s.pending.Get(ticket, s.Now()); ok {
		p.aux = v
	}
	s.pmu.Unlock()
}

// TakePendingAux returns and clears the value kept with the ticket.
func (s *Service) TakePendingAux(ticket string) any {
	s.pmu.Lock()
	defer s.pmu.Unlock()
	if p, ok := s.pending.Get(ticket, s.Now()); ok {
		v := p.aux
		p.aux = nil
		return v
	}
	return nil
}

// Step2 is one attempt at the second step of a login. Attempts are throttled like passwords, in the same fixed-size
// counters that never evict (per client, per (username, client) pair, per username), whether or not the browser holds
// a device cookie: a device cookie does not skip the second factor. A ticket allows 5 failures, then it is gone.
type Step2 struct {
	s      *Service
	ticket string
	p      pendingLogin
	keys   attemptKeys
	rsv    reservation
}

// BeginStep2 takes the ticket and counts the attempt. ErrNoTicket: unknown, expired or from another client;
// ErrThrottled: a limit refuses it (RetryAfter says when the username gate opens).
func (s *Service) BeginStep2(ticket, client string) (*Step2, time.Duration, error) {
	s.pmu.Lock()
	p, ok := s.pending.Get(ticket, s.Now())
	var pl pendingLogin
	if ok {
		pl = *p
	}
	s.pmu.Unlock()
	cl := ClientKey(client)
	if !ok || pl.client != cl {
		return nil, 0, ErrNoTicket
	}
	lower := strings.ToLower(pl.username)
	keys := attemptKeys{client: "2c:" + cl, pair: "2p:" + lower + "\x00" + cl, user: "2u:" + lower}
	rsv, ok, retry := s.attempt(keys)
	if !ok {
		return nil, retry, ErrThrottled
	}
	return &Step2{s: s, ticket: ticket, p: pl, keys: keys, rsv: rsv}, 0, nil
}

// User is the account being logged in.
func (st *Step2) User() User {
	u, _ := st.s.UserByID(st.p.userID)
	return u
}

// CheckTOTP verifies a code of an authenticator app (a step is used once). A locked account refuses it without
// looking at the code; the cap is checked and the answer counted in one step, and a right answer gives its count back.
// The error is the database not answering: the code is neither accepted nor counted as wrong.
func (st *Step2) CheckTOTP(code string) (bool, error) {
	e, ok := st.s.reserveSecond(st.p.userID)
	if !ok {
		return false, nil
	}
	good, err := st.s.checkTOTP(st.p.userID, code)
	if err != nil {
		st.s.releaseSecond(st.p.userID, e)
		return false, err
	}
	if good {
		st.s.releaseSecond(st.p.userID, e)
		return true, nil
	}
	st.s.secondWrong(st.p.userID, e)
	return false, nil
}

// CheckRecovery spends a recovery code. A locked account takes it (a code cannot be guessed); a wrong one counts
// towards the cap.
func (st *Step2) CheckRecovery(code string) (bool, error) {
	good, err := st.s.useRecovery(st.p.userID, code)
	if err != nil || good {
		return good, err
	}
	st.s.noteSecondFailure(st.p.userID)
	return false, nil
}

// Abort gives the attempt back when the database did not answer: the answer was neither right nor wrong.
func (st *Step2) Abort() { st.s.refund(st.keys, st.rsv) }

// Fail records a wrong answer: the limits it reached (each once) and, after five, the ticket is dropped.
func (st *Step2) Fail() []Lock {
	locks := st.s.failed(st.keys)
	st.s.pmu.Lock()
	if p, ok := st.s.pending.Get(st.ticket, st.s.Now()); ok {
		p.tries++
		if p.tries >= pendingTries {
			st.s.pending.Delete(st.ticket)
		}
	}
	st.s.pmu.Unlock()
	return locks
}

// Done finishes the login after a right answer: it takes the attempt back, spends the ticket and opens a full session.
func (st *Step2) Done(method string) (LoginResult, error) {
	s := st.s
	s.pmu.Lock()
	_, live := s.pending.Get(st.ticket, s.Now())
	s.pending.Delete(st.ticket)
	s.pmu.Unlock()
	if !live { // spent by a parallel request
		return LoginResult{}, ErrNoTicket
	}
	s.succeeded(st.keys, st.rsv)
	u, ok, err := s.UserByIDErr(st.p.userID)
	if err != nil {
		return LoginResult{}, err
	}
	if !ok || u.Disabled {
		return LoginResult{}, ErrInvalid
	}
	if allowed, err := s.localAllowed(u.ID); err != nil {
		return LoginResult{}, err
	} else if !allowed {
		return LoginResult{}, ErrInvalid
	}
	// the hash the password was checked against at the first step: a password changed meanwhile ends this login
	return s.startSessionChecked(u, st.p.hash, SessionTTL, method, StageFull, secondNeedOf(method))
}

// ---- sessions: stage, freshness, list ----

// SessionInfo describes a session of an account.
type SessionInfo struct {
	SID       string
	Stage     string
	Method    string
	CreatedAt time.Time
	ExpiresAt time.Time
	FreshAt   time.Time
}

const sessionCols = `sid,stage,method,created_at,expires_at,fresh_at`

func scanSession(r interface{ Scan(...any) error }) (SessionInfo, error) {
	var i SessionInfo
	var c, e, f string
	err := r.Scan(&i.SID, &i.Stage, &i.Method, &c, &e, &f)
	i.CreatedAt, i.ExpiresAt, i.FreshAt = store.ParseTime(c), store.ParseTime(e), store.ParseTime(f)
	return i, err
}

// SessionOf describes a live session token.
func (s *Service) SessionOf(token string) (SessionInfo, bool) {
	i, ok, _ := s.SessionOfErr(token)
	return i, ok
}

// SessionOfErr is SessionOf that tells a missing session from a database that did not answer.
func (s *Service) SessionOfErr(token string) (SessionInfo, bool, error) {
	if token == "" {
		return SessionInfo{}, false, nil
	}
	i, err := scanSession(s.db.DB.QueryRow(`SELECT `+sessionCols+` FROM auth_sessions WHERE token_hash=? AND expires_at>?`, hashToken(token), store.Time(s.Now())))
	if errors.Is(err, sql.ErrNoRows) {
		return SessionInfo{}, false, nil
	}
	return i, err == nil, err
}

// SessionsOf lists the live sessions of an account.
func (s *Service) SessionsOf(userID string) ([]SessionInfo, error) {
	rows, err := s.db.DB.Query(`SELECT `+sessionCols+` FROM auth_sessions WHERE user_id=? AND expires_at>? ORDER BY created_at DESC`, userID, store.Time(s.Now()))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SessionInfo
	for rows.Next() {
		i, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, i)
	}
	return out, rows.Err()
}

// Fresh says whether the session passed a strong check within FreshTTL: the login itself (password, second factor,
// passkey or provider) or a reauth.
func (s *Service) Fresh(token string) bool {
	i, ok := s.SessionOf(token)
	return ok && !i.FreshAt.IsZero() && s.Now().Sub(i.FreshAt) <= FreshTTL
}

// Reauthed says whether the session passed an explicit check within FreshTTL: a reauth (second factor, password or
// provider again), not the login itself. Adding or removing a factor needs it (review of PR #54, minor 3).
func (s *Service) Reauthed(token string) bool {
	var at string
	err := s.db.DB.QueryRow(`SELECT reauth_at FROM auth_sessions WHERE token_hash=? AND expires_at>?`, hashToken(token), store.Time(s.Now())).Scan(&at)
	t := store.ParseTime(at)
	return err == nil && !t.IsZero() && s.Now().Sub(t) <= FreshTTL
}

// markFresh records an explicit reauth: the session is fresh and reauthed from now.
func (s *Service) markFresh(token string) error {
	t := store.Time(s.Now())
	_, err := s.db.DB.Exec(`UPDATE auth_sessions SET fresh_at=?, reauth_at=? WHERE token_hash=?`, t, t, hashToken(token))
	return err
}

// SessionRef is the id of a live session (what a provider reauth carries through the provider's redirect).
func (s *Service) SessionRef(token string) (sid string, ok bool) {
	i, ok := s.SessionOf(token)
	return i.SID, ok
}

// ReauthProvider marks a session fresh after its person logged in at the provider again, only when that login was
// by the same account: the session stays, no account is switched. false: no such live session of that account, the
// account is disabled, or its provider is not usable.
func (s *Service) ReauthProvider(sid, userID string) bool {
	if sid == "" {
		return false
	}
	var h, provider string
	err := s.db.DB.QueryRow(`SELECT a.token_hash,u.provider FROM auth_sessions a JOIN users u ON u.id=a.user_id
		WHERE a.sid=? AND a.user_id=? AND a.expires_at>? AND u.disabled=0 AND a.stage=?`, sid, userID, store.Time(s.Now()), StageFull).Scan(&h, &provider)
	if err != nil || provider == LocalProvider || s.ProviderUsable == nil || !s.ProviderUsable(provider) {
		return false
	}
	t := store.Time(s.Now())
	res, err := s.db.DB.Exec(`UPDATE auth_sessions SET fresh_at=?, reauth_at=? WHERE token_hash=?`, t, t, h)
	if err != nil {
		return false
	}
	n, _ := res.RowsAffected()
	return n == 1
}

// RevokeSession ends one session of an account by its id; open streams of it end too.
func (s *Service) RevokeSession(userID, sid string) (bool, error) {
	var h string
	if err := s.db.DB.QueryRow(`SELECT token_hash FROM auth_sessions WHERE user_id=? AND sid=?`, userID, sid).Scan(&h); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	if _, err := s.db.DB.Exec(`DELETE FROM auth_sessions WHERE token_hash=?`, h); err != nil {
		return false, err // the session still lives: never say it ended
	}
	s.cancelWatchers(h)
	return true, nil
}

// RevokeOthers ends every session of the account except the one with this token.
func (s *Service) RevokeOthers(userID, keepToken string) error {
	keep := hashToken(keepToken)
	rows, err := s.db.DB.Query(`SELECT token_hash FROM auth_sessions WHERE user_id=? AND token_hash<>?`, userID, keep)
	if err != nil {
		return err
	}
	var hs []string
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			rows.Close()
			return err
		}
		hs = append(hs, h)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	if _, err := s.db.DB.Exec(`DELETE FROM auth_sessions WHERE user_id=? AND token_hash<>?`, userID, keep); err != nil {
		return err
	}
	for _, h := range hs {
		s.cancelWatchers(h)
	}
	return nil
}

func (s *Service) cancelWatchers(hash string) {
	s.wmu.Lock()
	for w := range s.watchers[hash] {
		w.cancel()
	}
	s.wmu.Unlock()
}

// Promote replaces an enrolment-only session by a full one once the account has a second factor: the old token
// is ended (a new session id after a change of privilege).
func (s *Service) Promote(token string) (LoginResult, error) {
	u, ok := s.UserOf(token)
	if !ok {
		return LoginResult{}, ErrInvalid
	}
	i, ok := s.SessionOf(token)
	if !ok || i.Stage != StageEnrol {
		return LoginResult{}, ErrInvalid
	}
	if has, err := s.HasSecondFactorErr(u.ID); err != nil {
		return LoginResult{}, err
	} else if !has {
		return LoginResult{}, ErrInvalid
	}
	hash, err := s.passwordHash(u.ID)
	if err != nil {
		return LoginResult{}, err
	}
	res, err := s.startSessionChecked(u, hash, SessionTTL, i.Method+"+2fa", StageFull, needAnySecond)
	if err != nil {
		return res, err
	}
	if err := s.markFresh(res.Token); err != nil { // the person just proved the factor they enrolled
		return res, err
	}
	return res, s.Logout(token)
}

// Reauth makes the session fresh: a user with a second factor proves it ("totp" or "recovery"), a user without one
// types the password ("password"). Attempts are throttled like logins. ErrBadCode: wrong.
func (s *Service) Reauth(ctx context.Context, token, client, method, value string) error {
	u, ok := s.UserOf(token)
	if !ok {
		return ErrInvalid
	}
	p, found, err := s.userProviderErr(u.ID)
	if err != nil {
		return err
	}
	if !found || p != LocalProvider {
		return ErrProviderUser
	}
	has, err := s.HasSecondFactorErr(u.ID)
	if err != nil {
		return err
	}
	switch {
	case method == "password" && !has:
		guess := "w:" + u.ID
		if _, ok, _ := s.attempt(attemptKeys{device: guess}); !ok {
			return ErrThrottled
		}
		hash, err := s.passwordHash(u.ID)
		if err != nil {
			s.refund(attemptKeys{device: guess}, reservation{})
			return err
		}
		good, err := s.check(ctx, hash, value, true)
		if err != nil {
			return err
		}
		if !good {
			return ErrBadCode
		}
		s.forget(guess)
	case (method == "totp" || method == "recovery") && has:
		var rsvd *secondEntry
		if method == "totp" {
			var ok bool
			if rsvd, ok = s.reserveSecond(u.ID); !ok {
				return ErrSecondLocked
			}
		}
		cl := ClientKey(client)
		lower := strings.ToLower(u.Username)
		keys := attemptKeys{client: "2c:" + cl, pair: "2p:" + lower + "\x00" + cl, user: "2u:" + lower}
		rsv, ok, _ := s.attempt(keys)
		if !ok {
			if rsvd != nil {
				s.releaseSecond(u.ID, rsvd)
			}
			return ErrThrottled
		}
		var good bool
		var gerr error
		if method == "totp" {
			good, gerr = s.checkTOTP(u.ID, value)
		} else {
			good, gerr = s.useRecovery(u.ID, value)
		}
		if gerr != nil { // the database did not answer: not a wrong code, nothing is counted
			if rsvd != nil {
				s.releaseSecond(u.ID, rsvd)
			}
			s.refund(keys, rsv)
			return gerr
		}
		if !good {
			s.failed(keys)
			if rsvd == nil {
				s.noteSecondFailure(u.ID)
			} else { // a wrong TOTP answer stays counted by its reservation
				s.secondWrong(u.ID, rsvd)
			}
			return ErrBadCode
		}
		if rsvd != nil {
			s.releaseSecond(u.ID, rsvd)
		}
		s.succeeded(keys, rsv)
	default:
		return ErrNoFactor
	}
	return s.markFresh(token)
}

// MarkFreshAfterPasskey makes the session fresh after the API verified a passkey assertion for it.
func (s *Service) MarkFreshAfterPasskey(token string) error { return s.markFresh(token) }

// PasswordlessGuard counts an attempt of a passkey-only login for the client (the client counter of the throttle);
// done(true) takes it back after a success.
func (s *Service) PasswordlessGuard(client string) (done func(success bool), ok bool) {
	keys := attemptKeys{client: "k:" + ClientKey(client)}
	rsv, ok, _ := s.attempt(keys)
	if !ok {
		return nil, false
	}
	return func(success bool) {
		if success {
			s.succeeded(keys, rsv)
		} else {
			s.failed(keys)
		}
	}, true
}

// PasskeySession opens a full session for an account that just signed in with a passkey alone. The account must
// be local, enabled, allowed to log in now (the local-login switch and the break-glass rule) and have passkey login on.
func (s *Service) PasskeySession(userID string) (LoginResult, error) {
	u, ok, err := s.UserByIDErr(userID)
	if err != nil {
		return LoginResult{}, err
	}
	if !ok || u.Disabled {
		return LoginResult{}, ErrInvalid
	}
	if can, err := s.CanLogInErr(userID); err != nil {
		return LoginResult{}, err
	} else if !can {
		return LoginResult{}, ErrInvalid
	}
	p, found, err := s.userProviderErr(userID)
	if err != nil {
		return LoginResult{}, err
	}
	f, err := s.FactorsOf(userID)
	if err != nil {
		return LoginResult{}, err
	}
	if !found || p != LocalProvider || !f.PasskeyLogin {
		return LoginResult{}, ErrInvalid
	}
	hash, err := s.passwordHash(userID)
	if err != nil {
		return LoginResult{}, err
	}
	return s.startSessionChecked(u, hash, SessionTTL, "passkey", StageFull, needPasskeyLogin)
}

// DeleteRecoveryCodes removes the recovery codes of an account (its last second factor went).
func (s *Service) DeleteRecoveryCodes(userID string) error {
	_, err := s.db.DB.Exec(`DELETE FROM recovery_codes WHERE user_id=?`, userID)
	return err
}

// SecondGuard counts an attempt of a code check outside a login (the confirmation of an enrolment) in the throttle of
// the second step; done(true) takes the attempt back.
func (s *Service) SecondGuard(username, client string) (done func(success bool), ok bool) {
	cl := ClientKey(client)
	lower := strings.ToLower(username)
	keys := attemptKeys{client: "2c:" + cl, pair: "2p:" + lower + "\x00" + cl, user: "2u:" + lower}
	rsv, ok, _ := s.attempt(keys)
	if !ok {
		return nil, false
	}
	return func(success bool) {
		if success {
			s.succeeded(keys, rsv)
		} else {
			s.failed(keys)
		}
	}, true
}

// UserByName returns the local or provider account of a login name (case-insensitive).
func (s *Service) UserByName(name string) (User, bool) {
	u, ok, _ := s.UserByNameErr(name)
	return u, ok
}

// UserByNameErr is UserByName that tells a missing account from a database that did not answer.
func (s *Service) UserByNameErr(name string) (User, bool, error) {
	name = strings.TrimSpace(name)
	if !store.Storable(name) { // no account has such a name; the database is not asked
		return User{}, false, nil
	}
	u, err := scanUser(s.db.DB.QueryRow(`SELECT `+userCols+` FROM users WHERE username=?`, name))
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !sameName(name, u.Username)) { // see sameName
		return User{}, false, nil
	}
	return u, err == nil, err
}
