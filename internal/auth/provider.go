// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package auth

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
)

// LocalProvider is the provider of password accounts.
const LocalProvider = "local"

const keyLocalOff = "local_login_off"

// ErrProviderUser is returned for what only a local account can do (an invite
// link, a password): a link or a password on a provider account would let
// whoever holds it take the account over.
var ErrProviderUser = errors.New("auth: account belongs to a login provider")

var localMu sync.Mutex

const keyBreakGlass = "breakglass_id"

// IsAdminName says whether a username is the reserved name of the original admin ("admin", in any case): nobody
// else can make an account of that name, not even once the admin is deleted.
func IsAdminName(username string) bool { return strings.EqualFold(username, AdminUsername) }

// IsBreakGlass says whether an account is the break-glass account: the original admin of the install, kept by
// user id (a name can be made again after the account was deleted). It works while local login is switched off
// for everyone else.
//
// A database that does not answer reads as "not break-glass" (the exception to a switched-off local login does not
// apply): IsBreakGlass is for display and for rules where "no" is the careful answer, isBreakGlass tells them apart.
func (s *Service) IsBreakGlass(userID string) bool {
	ok, _ := s.isBreakGlass(userID)
	return ok
}

func (s *Service) isBreakGlass(userID string) (bool, error) {
	if userID == "" {
		return false, nil
	}
	v, _, err := s.db.SettingErr(keyBreakGlass)
	return err == nil && v == userID, err
}

func (s *Service) setBreakGlass(userID string) error { return s.db.SetSetting(keyBreakGlass, userID) }

// keyBreakGlassDone says the break-glass account was decided for this install (set, or none found): the
// backfill runs once, so a later account can never become break-glass by being the oldest.
const keyBreakGlassDone = "breakglass_done"

// backfillBreakGlass decides the break-glass account of an install from before the id was kept, once: the
// original admin is the account that migration 2 made, the oldest local account, and it must still hold a direct
// Super admin binding with scope all. The name is not looked at (an account of that name could have been made
// after the original was deleted). If the oldest local account is not such an account, there is none and that is
// logged once.
func (s *Service) backfillBreakGlass() {
	// an unreadable setting is not "unset": deciding now could make the wrong account break-glass for good
	if v, _, err := s.db.SettingErr(keyBreakGlass); err != nil || v != "" {
		return
	}
	if v, _, err := s.db.SettingErr(keyBreakGlassDone); err != nil || v == "1" {
		return
	}
	var id string
	// the oldest local account; accounts of the same second: insertion order on SQLite, by id on PostgreSQL
	err := s.db.DB.QueryRow(`SELECT o.id FROM (SELECT id FROM users WHERE provider='local' ORDER BY ` + s.db.OldestFirst("created_at", "id") + ` LIMIT 1) o
		WHERE EXISTS (SELECT 1 FROM bindings WHERE subject='user:'||o.id AND role_id='super_admin' AND scope_kind='all')`).Scan(&id)
	switch {
	case err == nil:
		if err := s.setBreakGlass(id); err != nil {
			log.Printf("auth: cannot record the break-glass account, will retry at the next start: %v", err)
			return
		}
	case errors.Is(err, sql.ErrNoRows):
		log.Printf("auth: no break-glass account: the oldest local account is not a Super admin (the original admin was deleted?)")
	default:
		log.Printf("auth: cannot look for the break-glass account, will retry at the next start: %v", err)
		return
	}
	if err := s.db.SetSetting(keyBreakGlassDone, "1"); err != nil {
		log.Printf("auth: cannot record that the break-glass account was decided: %v", err)
	}
}

// LocalLoginOff says whether password login is switched off (the break-glass
// account excepted). A database that does not answer reads as "off": the careful answer, for display and for rules
// where "off" refuses; LocalLoginOffErr tells the two apart.
func (s *Service) LocalLoginOff() bool {
	off, err := s.LocalLoginOffErr()
	return off || err != nil
}

// LocalLoginOffErr is LocalLoginOff with the database error.
func (s *Service) LocalLoginOffErr() (bool, error) {
	v, _, err := s.db.SettingErr(keyLocalOff)
	return v == "1", err
}

// localNotBreakGlass selects the local accounts but the break-glass one (the argument is the break-glass setting key).
const localNotBreakGlass = `SELECT id FROM users WHERE provider='local' AND id <> COALESCE((SELECT value FROM settings WHERE key=?), '')`

// endLocalSessionsTx deletes the sessions of every local account but the break-glass one and returns their ids (the
// open streams of these are cancelled by the caller once the transaction is committed).
func (s *Service) endLocalSessionsTx(tx *sql.Tx) ([]string, error) {
	rows, err := tx.Query(localNotBreakGlass, keyBreakGlass)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`DELETE FROM auth_sessions WHERE user_id IN (`+localNotBreakGlass+`)`, keyBreakGlass); err != nil {
		return nil, err
	}
	return ids, nil
}

// SetLocalLoginOff switches password login off or on. Turning it off ends the
// sessions of every local account but the break-glass one, in the same transaction: a failure leaves neither the
// switch nor the sessions changed, and calling it again with the switch already off ends the sessions that are
// left. The caller checks the lockout rule first.
func (s *Service) SetLocalLoginOff(off bool) error {
	localMu.Lock()
	defer localMu.Unlock()
	tx, err := s.db.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := s.SetLocalLoginOffTx(tx, off); err != nil {
		return err
	}
	var ids []string
	if off {
		if ids, err = s.endLocalSessionsTx(tx); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.cancelUsers(ids)
	return nil
}

// localAllowed says whether a local account may use its password now. The error is the database not answering: a
// login must then stop, since "off" cannot be told from "on".
func (s *Service) localAllowed(userID string) (bool, error) {
	off, err := s.LocalLoginOffErr()
	if err != nil || !off {
		return err == nil, err
	}
	return s.isBreakGlass(userID)
}

// ProviderMaxUsername keeps the provider id prefix of generated names short.
const providerNamePrefix = 18

// ProviderUser returns the account linked to (provider, subject), or creates
// it: an account without password whose name is generated (the provider id and
// random letters, so it never equals an existing or look-alike name). Nothing
// but the pair links an identity to an account: not an e-mail address, not a
// display name. created says it is new.
func (s *Service) ProviderUser(providerID, subject, displayName string) (User, bool, error) {
	if providerID == "" || providerID == LocalProvider || subject == "" {
		return User{}, false, ErrUsername
	}
	find := func() (User, bool, error) { return s.FindProviderUserErr(providerID, subject) }
	if u, ok, err := find(); err != nil {
		return User{}, false, err // not "no account yet": that would make a second one
	} else if ok {
		return u, false, nil
	}
	prefix := providerID
	if len(prefix) > providerNamePrefix {
		prefix = prefix[:providerNamePrefix]
	}
	displayName = strings.TrimSpace(displayName)
	if !validDisplayName(displayName) {
		displayName = ""
	}
	for try := 0; try < 5; try++ {
		var rnd [4]byte
		if _, err := rand.Read(rnd[:]); err != nil {
			return User{}, false, err
		}
		username := prefix + "-" + hex.EncodeToString(rnd[:])
		id, err := randomString(9)
		if err != nil {
			return User{}, false, err
		}
		id = "u_" + id
		dn := displayName
		if dn == "" {
			dn = username
		}
		if validUsername(username) != nil {
			continue
		}
		_, err = s.db.DB.Exec(`INSERT INTO users(id,username,display_name,password_hash,provider,external_id,created_at) VALUES(?,?,?,'',?,?,?)`,
			id, username, dn, providerID, subject, store.Time(s.Now()))
		if err == nil {
			return User{ID: id, Username: username, DisplayName: dn}, true, nil
		}
		if u, ok, ferr := find(); ferr == nil && ok { // a parallel first login made it
			return u, false, nil
		}
		if !store.IsUnique(err) {
			return User{}, false, err
		}
	}
	return User{}, false, ErrUserTaken
}

// ProviderUserIDs lists the accounts that belong to a provider other than local.
func (s *Service) ProviderUserIDs() ([]string, error) {
	rows, err := s.db.DB.Query(`SELECT id FROM users WHERE provider<>'local'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// ProviderUsersOf lists the accounts linked to one provider.
func (s *Service) ProviderUsersOf(provider string) ([]string, error) {
	rows, err := s.db.DB.Query(`SELECT id FROM users WHERE provider=?`, provider)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// SessionFor opens a session for an account that has just proved its identity
// at a provider. It refuses a disabled account and one whose provider is not
// usable now. short limits it to ShortSessionTTL (no refresh token: nothing asks
// the provider again).
func (s *Service) SessionFor(u User, short bool) (string, time.Duration, error) {
	cur, ok, err := s.UserByIDErr(u.ID)
	if err != nil {
		return "", 0, err
	}
	if !ok || cur.Disabled {
		return "", 0, ErrInvalid
	}
	p, found, err := s.userProviderErr(u.ID)
	if err != nil {
		return "", 0, err
	}
	if !found || p != LocalProvider && (s.ProviderUsable == nil || !s.ProviderUsable(p)) {
		return "", 0, ErrInvalid
	}
	ttl := SessionTTL
	if short {
		ttl = ShortSessionTTL
	}
	r, err := s.startSession(cur, "", ttl)
	return r.Token, ttl, err
}

// UsersOfProvider counts the accounts linked through a provider. An error is not "none": deleting a provider
// that has accounts is refused on the count.
func (s *Service) UsersOfProvider(providerID string) (int, error) {
	var n int
	err := s.db.DB.QueryRow(`SELECT COUNT(*) FROM users WHERE provider=?`, providerID).Scan(&n)
	return n, err
}

// FindProviderUser returns the account linked to (provider, subject), if any; a database that does not answer
// reads as "none", so use FindProviderUserErr where that decides.
func (s *Service) FindProviderUser(providerID, subject string) (User, bool) {
	u, ok, _ := s.FindProviderUserErr(providerID, subject)
	return u, ok
}

// FindProviderUserErr is FindProviderUser with the database error.
func (s *Service) FindProviderUserErr(providerID, subject string) (User, bool, error) {
	u, err := scanUser(s.db.DB.QueryRow(`SELECT `+userCols+` FROM users WHERE provider=? AND external_id=?`, providerID, subject))
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, false, nil
	}
	return u, err == nil, err
}

// ProviderOf returns the provider of an account ("local" for password accounts). A database that does not answer
// reads as "no such account"; ProviderOfErr tells them apart.
func (s *Service) ProviderOf(id string) (string, bool) { return s.userProvider(id) }

// ProviderOfErr is ProviderOf with the database error.
func (s *Service) ProviderOfErr(id string) (string, bool, error) { return s.userProviderErr(id) }

// IsBreakGlassErr is IsBreakGlass with the database error.
func (s *Service) IsBreakGlassErr(userID string) (bool, error) { return s.isBreakGlass(userID) }

// ProviderUsersCreatedBefore lists the provider accounts made before t that are enabled and never held a grant
// (see MarkGranted): the only ones that can be "waiting for access". A disabled account is kept (disabling is
// the way to keep a person out; deleting it would let the next login make a fresh one).
func (s *Service) ProviderUsersCreatedBefore(t time.Time) ([]User, error) {
	rows, err := s.db.DB.Query(`SELECT `+userCols+` FROM users WHERE provider<>'local' AND created_at<? AND disabled=0 AND ever_granted=0`, store.Time(t))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []User
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// MarkGranted records that a provider account holds a grant (a binding applies to it): from then on it never
// counts as waiting, whatever its groups do later. An error means the mark is not set.
func (s *Service) MarkGranted(userID string) error {
	_, err := s.db.DB.Exec(`UPDATE users SET ever_granted=1 WHERE id=? AND ever_granted=0`, userID)
	return err
}

// EverGranted says whether MarkGranted was called for the account (or the migration did). A database that does not
// answer reads as "yes": the careful answer, since "never granted" makes an account a candidate for removal.
func (s *Service) EverGranted(userID string) bool {
	var n int
	if err := s.db.DB.QueryRow(`SELECT ever_granted FROM users WHERE id=?`, userID).Scan(&n); err != nil {
		return !errors.Is(err, sql.ErrNoRows)
	}
	return n != 0
}

// ProviderUsersUnmarked lists the ids of the provider accounts that are not marked as granted.
func (s *Service) ProviderUsersUnmarked() ([]string, error) {
	rows, err := s.db.DB.Query(`SELECT id FROM users WHERE provider<>'local' AND ever_granted=0`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}
