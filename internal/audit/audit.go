// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Package audit is the log of who did what: every write action,
// login and failed login, RBAC change and opening of identifiers.
package audit

import (
	"context"
	"database/sql"
	"encoding/json"
	"log"
	"sync"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
)

// Actions written by the commander.
const (
	Login           = "login"
	LoginFailed     = "login.failed"
	LoginLocked     = "login.locked"
	Logout          = "logout"
	PasswordChange  = "password.change"
	IdentifiersOpen = "identifiers.open"
	ServerCreate    = "server.create"
	ServerUpdate    = "server.update"
	ServerDelete    = "server.delete"
	PlayerAction    = "player.action"
	PlayerErase     = "player.erase"
	// the optional chat moderation (internal/chatmod); none of them carries a message, a name or the key
	ChatModerationUpdate  = "chat_moderation.update"
	ChatModerationResend  = "chat_moderation.resend"
	ChatModerationDiscard = "chat_moderation.discard"
	ChatReview            = "chat.review"
	Console               = "console.run"
	Runtime               = "server.runtime"
	BanCreate             = "ban.create"
	BanLift               = "ban.lift"
	UpdatesCheck          = "updates.check"
	RBACChange            = "rbac.change"
	UserDisable           = "user.disable"
	SessionsRevoked       = "sessions.revoked"
	AccessDenied          = "access.denied"
	UserCreate            = "user.create"
	UserUpdate            = "user.update"
	UserEnable            = "user.enable"
	UserDelete            = "user.delete"
	InviteCreate          = "invite.create"
	InviteRevoke          = "invite.revoke"
	InviteAccept          = "invite.accept"
	RoleCreate            = "role.create"
	RoleUpdate            = "role.update"
	RoleDelete            = "role.delete"
	BindingAdd            = "binding.add"
	BindingRemove         = "binding.remove"
	SetupComplete         = "setup.complete"
	ProviderCreate        = "provider.create"
	ProviderUpdate        = "provider.update"
	ProviderDelete        = "provider.delete"
	ProviderTest          = "provider.test"
	ProviderLogin         = "provider.login"
	ProviderRevoked       = "provider.revoked"
	LocalLoginSet         = "login.local_switch"
	// two-factor login, passkeys and API tokens
	TwoFactorFailed    = "login.2fa_failed"
	TwoFactorEnable    = "twofactor.enable"
	TwoFactorDisable   = "twofactor.disable"
	TwoFactorReset     = "twofactor.reset"
	RecoveryUsed       = "twofactor.recovery_used"
	RecoveryRegenerate = "twofactor.recovery_regenerate"
	PasskeyAdd         = "passkey.add"
	PasskeyRename      = "passkey.rename"
	PasskeyRemove      = "passkey.remove"
	PasskeyLoginSet    = "passkey.login_switch"
	SessionRevoke      = "session.revoke"
	TokenCreate        = "token.create"
	TokenRevoke        = "token.revoke"
	RoleTwoFactor      = "role.require_two_factor"
	// SecondFactorLocked: an account reached the cap of wrong TOTP or recovery-code answers
	SecondFactorLocked = "user.2fa_locked"
)

// Entry is one audit row. Actor is the user name (or token name later).
type Entry struct {
	ID       int64     `json:"id"`
	TS       time.Time `json:"ts"`
	ActorID  string    `json:"actorId"`
	Actor    string    `json:"actor"`
	ServerID string    `json:"serverId"`
	Action   string    `json:"action"`
	Target   string    `json:"target"`
	Detail   string    `json:"detail"`
}

// Log writes and reads audit entries.
type Log struct {
	db  *store.Store
	Now func() time.Time

	// pending are entries the database did not take (it did not answer): kept in order and written first at the next
	// Add or Flush. At most maxPending; beyond it the oldest is dropped (and was logged in full when it failed).
	mu      sync.Mutex
	pending []Entry
}

const maxPending = 1000

// New returns the audit log of a database.
func New(db *store.Store) *Log { return &Log{db: db, Now: time.Now} }

// Add appends an entry. Rows stay: nothing deletes one, and the only edit is erasing a person (internal/erase), which
// replaces the player's name in the rows about them with "[removed]". A
// failing write is never returned (an audit problem must not turn a change that is done into an error): the entry
// is written to the program log in full and kept to be written when the database answers again (Flush, and the next
// Add, write what waits first, in order).
func (l *Log) Add(e Entry) {
	if l == nil {
		return
	}
	if e.TS.IsZero() {
		e.TS = l.Now()
	}
	e = clean(e)
	l.mu.Lock()
	defer l.mu.Unlock()
	l.pending = append(l.pending, e)
	if err := l.flushLocked(); err != nil {
		log.Printf("audit: not written, kept for later (%d waiting): %v; entry: %s %s actor=%q target=%q detail=%q", len(l.pending), err, store.Time(e.TS), e.Action, e.Actor, e.Target, e.Detail)
		if len(l.pending) > maxPending {
			l.pending = l.pending[len(l.pending)-maxPending:]
		}
	}
}

// Flush writes the entries that wait; it returns how many still wait.
func (l *Log) Flush() int {
	if l == nil {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.flushLocked(); err != nil {
		log.Printf("audit: %d entries still wait for the database: %v", len(l.pending), err)
	}
	return len(l.pending)
}

// Run writes the entries that wait every few seconds until ctx ends.
func (l *Log) Run(ctx context.Context) {
	t := time.NewTicker(10 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			l.mu.Lock()
			n := len(l.pending)
			l.mu.Unlock()
			if n > 0 {
				l.Flush()
			}
		}
	}
}

// clean makes the free text of an entry storable on both databases (store.CleanText): a path with a NUL byte is
// logged by the program, and must not be a row PostgreSQL refuses for good.
func clean(e Entry) Entry {
	e.ActorID, e.Actor, e.ServerID = store.CleanText(e.ActorID), store.CleanText(e.Actor), store.CleanText(e.ServerID)
	e.Action, e.Target, e.Detail = store.CleanText(e.Action), store.CleanText(e.Target), store.CleanText(e.Detail)
	return e
}

// flushLocked writes the waiting entries one by one, oldest first. It stops at a database that does not answer
// (store.Unavailable) and at every other failure that is not the entry's fault (a full or read-only database, a
// failover: the entry waits, within the limit of the queue). Only a row whose data the database refuses for good
// (store.IsDataError) would block every later row: it is written to the program log in full, dropped, and the next
// one is tried.
func (l *Log) flushLocked() error {
	for len(l.pending) > 0 {
		e := l.pending[0]
		if _, err := l.db.DB.Exec(`INSERT INTO audit(ts,actor_id,actor,server_id,action,target,detail) VALUES(?,?,?,?,?,?,?)`,
			store.Time(e.TS), e.ActorID, e.Actor, e.ServerID, e.Action, e.Target, e.Detail); err != nil {
			if !store.IsDataError(err) {
				return err // not the entry's fault (down, full, read-only, a failover): it waits
			}
			log.Printf("audit: an entry the database refuses was dropped: %v; entry: %s %s actor=%q target=%q detail=%q", err, store.Time(e.TS), e.Action, e.Actor, e.Target, e.Detail)
		}
		l.pending = l.pending[1:]
	}
	return nil
}

// ConfigActor is the actor of the changes the config file makes.
const ConfigActor = "config file"

// Config actions: one row per applied change of the config file (and the retention job).
const (
	ConfigApply       = "config.apply"
	ConfigRejected    = "config.rejected"
	ConfigStore       = "config.store"
	ConfigRetention   = "config.retention"
	ConfigExport      = "config.export"
	ConfigReload      = "config.reload"
	ConfigHostMode    = "config.host_mode"
	IdentifiersPurged = "identifiers.purge"
)

// AddTx appends an entry inside a transaction (the config apply writes its audit rows with the change).
func (l *Log) AddTx(tx *sql.Tx, e Entry) error {
	if e.TS.IsZero() {
		e.TS = l.Now()
	}
	e = clean(e)
	_, err := tx.Exec(`INSERT INTO audit(ts,actor_id,actor,server_id,action,target,detail) VALUES(?,?,?,?,?,?,?)`,
		store.Time(e.TS), e.ActorID, e.Actor, e.ServerID, e.Action, e.Target, e.Detail)
	return err
}

// Filter selects entries.
type Filter struct {
	ServerID string
	Action   string
	Limit    int
}

// List returns entries, newest first.
func (l *Log) List(f Filter) ([]Entry, error) {
	if f.Limit <= 0 || f.Limit > 1000 {
		f.Limit = 200
	}
	rows, err := l.db.DB.Query(`SELECT id,ts,actor_id,actor,server_id,action,target,detail FROM audit
		WHERE (?='' OR server_id=?) AND (?='' OR action=?) ORDER BY id DESC LIMIT ?`, f.ServerID, f.ServerID, f.Action, f.Action, f.Limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Entry
	for rows.Next() {
		var e Entry
		var ts string
		if err := rows.Scan(&e.ID, &ts, &e.ActorID, &e.Actor, &e.ServerID, &e.Action, &e.Target, &e.Detail); err != nil {
			return nil, err
		}
		e.TS = store.ParseTime(ts)
		out = append(out, e)
	}
	return out, rows.Err()
}

// Query selects entries for the audit view.
type Query struct {
	Actor    string // user name, case-insensitive
	ServerID string
	Action   string
	From, To time.Time // inclusive; zero = open
	// Restrict limits the rows to those of Servers (none at all if Servers is
	// empty): global rows and rows of deleted servers are then left out.
	Restrict bool
	Servers  []string
	// Exclude leaves out the rows of these servers (and keeps global rows and
	// rows of other, e.g. deleted, servers).
	Exclude []string
	Limit   int // default 50, at most 200
	Offset  int
}

// MaxPage is the most rows Search returns.
const MaxPage = 200

// Search returns a page, newest first, and the number of all matches.
func (l *Log) Search(q Query) ([]Entry, int, error) {
	if q.Limit <= 0 {
		q.Limit = 50
	}
	if q.Limit > MaxPage {
		q.Limit = MaxPage
	}
	if q.Offset < 0 {
		q.Offset = 0
	}
	if !store.Storable(q.Actor) || !store.Storable(q.ServerID) || !store.Storable(q.Action) {
		return []Entry{}, 0, nil // stored text is cleaned: nothing holds such a value, and the database is not asked
	}
	where, args := `WHERE 1=1`, []any{}
	if q.Actor != "" {
		where += ` AND actor=? COLLATE NOCASE`
		args = append(args, q.Actor)
	}
	if q.ServerID != "" {
		where += ` AND server_id=?`
		args = append(args, q.ServerID)
	}
	if q.Action != "" {
		where += ` AND action=?`
		args = append(args, q.Action)
	}
	if !q.From.IsZero() {
		where += ` AND ts>=?`
		args = append(args, store.Time(q.From))
	}
	if !q.To.IsZero() {
		where += ` AND ts<=?`
		args = append(args, store.Time(q.To))
	}
	if q.Restrict {
		ids, _ := json.Marshal(append([]string{}, q.Servers...))
		where += ` AND server_id<>'' AND server_id IN (SELECT value FROM ` + l.db.JSONEach(`?`) + `)`
		args = append(args, string(ids))
	}
	if len(q.Exclude) > 0 {
		ids, _ := json.Marshal(q.Exclude)
		where += ` AND server_id NOT IN (SELECT value FROM ` + l.db.JSONEach(`?`) + `)`
		args = append(args, string(ids))
	}
	var total int
	if err := l.db.DB.QueryRow(`SELECT COUNT(*) FROM audit `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := l.db.DB.Query(`SELECT id,ts,actor_id,actor,server_id,action,target,detail FROM audit `+where+` ORDER BY id DESC LIMIT ? OFFSET ?`,
		append(args, q.Limit, q.Offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []Entry{}
	for rows.Next() {
		var e Entry
		var ts string
		if err := rows.Scan(&e.ID, &ts, &e.ActorID, &e.Actor, &e.ServerID, &e.Action, &e.Target, &e.Detail); err != nil {
			return nil, 0, err
		}
		e.TS = store.ParseTime(ts)
		out = append(out, e)
	}
	return out, total, rows.Err()
}

// Actions is every action name the commander writes, for the filter list.
var Actions = []string{Login, LoginFailed, LoginLocked, Logout, PasswordChange, IdentifiersOpen, ServerCreate, ServerUpdate, ServerDelete,
	PlayerAction, PlayerErase, ChatModerationUpdate, ChatModerationResend, ChatModerationDiscard, ChatReview, Console, Runtime, BanCreate, BanLift, UpdatesCheck, RBACChange, UserCreate, UserUpdate, UserDisable, UserEnable, UserDelete,
	InviteCreate, InviteRevoke, InviteAccept, RoleCreate, RoleUpdate, RoleDelete, BindingAdd, BindingRemove, SetupComplete, SessionsRevoked, AccessDenied,
	TwoFactorFailed, TwoFactorEnable, TwoFactorDisable, TwoFactorReset, RecoveryUsed, RecoveryRegenerate, PasskeyAdd, PasskeyRename, PasskeyRemove,
	PasskeyLoginSet, SessionRevoke, TokenCreate, TokenRevoke, RoleTwoFactor, SecondFactorLocked}
