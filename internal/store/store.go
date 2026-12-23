// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Package store opens the database and applies the schema migrations that live
// in this file: SQLite (pure Go driver, WAL; the default) or PostgreSQL 15 and
// later (postgres.go). The queries of the other packages are written once and
// run on both; what differs is in this package (dialect.go, pgdriver.go).
package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

// Store wraps the database handle shared by all packages.
type Store struct {
	DB   *sql.DB
	path string   // the SQLite file
	pg   *pgState // PostgreSQL, nil on SQLite
	// unlock releases the lock of the data folder (OpenLocked); nil when there is none
	unlock func()
}

var migrations = []string{
	`CREATE TABLE servers (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL UNIQUE COLLATE NOCASE,
		host TEXT NOT NULL,
		rcon_port INTEGER NOT NULL,
		game_port INTEGER,
		password TEXT NOT NULL DEFAULT '',
		password_file TEXT NOT NULL DEFAULT '',
		runtime TEXT NOT NULL DEFAULT 'none',
		unit TEXT NOT NULL DEFAULT '',
		user_unit INTEGER NOT NULL DEFAULT 0,
		update_command TEXT NOT NULL DEFAULT '',
		auto_update_when_empty INTEGER NOT NULL DEFAULT 0,
		tags TEXT NOT NULL DEFAULT '[]',
		created_at TEXT NOT NULL
	);
	CREATE TABLE settings (key TEXT PRIMARY KEY, value TEXT NOT NULL);
	CREATE TABLE auth_sessions (
		token_hash TEXT PRIMARY KEY,
		created_at TEXT NOT NULL,
		expires_at TEXT NOT NULL
	);
	CREATE TABLE bans (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		name TEXT NOT NULL DEFAULT '',
		hwid TEXT NOT NULL DEFAULT '',
		steam_id TEXT NOT NULL DEFAULT '',
		uuid TEXT NOT NULL DEFAULT '',
		ip TEXT NOT NULL DEFAULT '',
		match_ip INTEGER NOT NULL DEFAULT 0,
		reason TEXT NOT NULL DEFAULT '',
		server_id TEXT,
		created_at TEXT NOT NULL,
		expires_at TEXT,
		lifted_at TEXT,
		hits INTEGER NOT NULL DEFAULT 0,
		last_hit_at TEXT
	);
	CREATE TABLE player_sessions (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		server_id TEXT NOT NULL,
		player_id TEXT NOT NULL,
		name TEXT NOT NULL,
		team TEXT NOT NULL DEFAULT '',
		ip TEXT NOT NULL DEFAULT '',
		hwid TEXT NOT NULL DEFAULT '',
		uuid TEXT NOT NULL DEFAULT '',
		steam_id TEXT NOT NULL DEFAULT '',
		joined_at TEXT NOT NULL,
		left_at TEXT
	);
	CREATE INDEX player_sessions_server ON player_sessions(server_id, joined_at DESC);
	CREATE INDEX player_sessions_open ON player_sessions(server_id, player_id) WHERE left_at IS NULL;
	CREATE TABLE modlog (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		server_id TEXT NOT NULL,
		day TEXT NOT NULL,
		ts TEXT NOT NULL,
		kind TEXT NOT NULL,
		text TEXT NOT NULL
	);
	CREATE INDEX modlog_day ON modlog(server_id, day);`,

	// 2: accounts, roles, bindings, audit; sessions per user; ban reach.
	// The old admin password becomes user "admin" bound to Super admin (all
	// servers); sessions have no user and are dropped. bans.server_id stays
	// (set = reach server, NULL = reach all).
	`CREATE TABLE users (
		id TEXT PRIMARY KEY,
		username TEXT NOT NULL UNIQUE COLLATE NOCASE,
		display_name TEXT NOT NULL DEFAULT '',
		password_hash TEXT NOT NULL DEFAULT '',
		provider TEXT NOT NULL DEFAULT 'local',
		external_id TEXT NOT NULL DEFAULT '',
		disabled INTEGER NOT NULL DEFAULT 0,
		created_at TEXT NOT NULL,
		last_login_at TEXT NOT NULL DEFAULT ''
	);
	CREATE TABLE roles (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL UNIQUE COLLATE NOCASE,
		permissions TEXT NOT NULL DEFAULT '[]',
		created_at TEXT NOT NULL
	);
	CREATE TABLE bindings (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		role_id TEXT NOT NULL,
		subject TEXT NOT NULL,
		scope_kind TEXT NOT NULL,
		scope_values TEXT NOT NULL DEFAULT '[]',
		created_at TEXT NOT NULL
	);
	CREATE INDEX bindings_subject ON bindings(subject);
	CREATE TABLE audit (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		ts TEXT NOT NULL,
		actor_id TEXT NOT NULL DEFAULT '',
		actor TEXT NOT NULL DEFAULT '',
		server_id TEXT NOT NULL DEFAULT '',
		action TEXT NOT NULL,
		target TEXT NOT NULL DEFAULT '',
		detail TEXT NOT NULL DEFAULT ''
	);
	CREATE INDEX audit_ts ON audit(ts);
	CREATE INDEX audit_server ON audit(server_id, ts);
	DELETE FROM auth_sessions;
	ALTER TABLE auth_sessions ADD COLUMN user_id TEXT NOT NULL DEFAULT '';
	ALTER TABLE bans ADD COLUMN reach TEXT NOT NULL DEFAULT 'all';
	ALTER TABLE bans ADD COLUMN tags TEXT NOT NULL DEFAULT '[]';
	ALTER TABLE bans ADD COLUMN created_by TEXT NOT NULL DEFAULT '';
	ALTER TABLE bans ADD COLUMN lifted_by TEXT NOT NULL DEFAULT '';
	UPDATE bans SET reach='server' WHERE server_id IS NOT NULL;
	ALTER TABLE modlog ADD COLUMN actor TEXT NOT NULL DEFAULT '';
	INSERT INTO users(id,username,display_name,password_hash,provider,external_id,disabled,created_at)
		SELECT 'u_'||lower(hex(randomblob(8))),'admin','admin',value,'local','',0,strftime('%Y-%m-%dT%H:%M:%SZ','now')
		FROM settings WHERE key='admin_password_hash';
	INSERT INTO bindings(role_id,subject,scope_kind,scope_values,created_at)
		SELECT 'super_admin','user:'||id,'all','[]',strftime('%Y-%m-%dT%H:%M:%SZ','now') FROM users WHERE username='admin';
	DELETE FROM settings WHERE key='admin_password_hash';`,

	// 3: the servers a ban's identifier values came from (JSON list). NULL =
	// unknown (bans from before this column): the values then need
	// players.view_identifiers on every server.
	// Ids of deleted servers are never given to a new server.
	`ALTER TABLE bans ADD COLUMN sources TEXT;
	CREATE TABLE retired_servers (id TEXT PRIMARY KEY, retired_at TEXT NOT NULL);`,

	// 4: invite links (single use, expiring, revocable). Only the SHA-256 of the
	// token is stored; the user's password hash is empty until the invite is used.
	`CREATE TABLE invites (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		user_id TEXT NOT NULL,
		token_hash TEXT NOT NULL UNIQUE,
		created_by TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL,
		expires_at TEXT NOT NULL,
		used_at TEXT,
		revoked_at TEXT
	);
	CREATE INDEX invites_user ON invites(user_id);`,

	// 5: an invite remembers who made it (created_by_id), so accepting it can
	// re-check that creator's authority. The creator of the invites that exist
	// is unknown, so every pending one is revoked.
	`ALTER TABLE invites ADD COLUMN created_by_id TEXT NOT NULL DEFAULT '';
	UPDATE invites SET revoked_at=strftime('%Y-%m-%dT%H:%M:%SZ','now') WHERE used_at IS NULL AND revoked_at IS NULL;`,

	// 6: login providers (client secrets encrypted by internal/idp), the ids
	// they once had (never reused: group bindings name them), and the linked
	// identity of provider users (groups read from the provider with the time
	// they stay valid, the encrypted refresh token). An identity is
	// (provider, external id) on the users row and unique.
	`CREATE TABLE providers (
		id TEXT PRIMARY KEY,
		kind TEXT NOT NULL,
		name TEXT NOT NULL UNIQUE COLLATE NOCASE,
		enabled INTEGER NOT NULL DEFAULT 0,
		config TEXT NOT NULL DEFAULT '{}',
		secret_enc TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL
	);
	CREATE TABLE retired_providers (id TEXT PRIMARY KEY, retired_at TEXT NOT NULL);
	CREATE TABLE identities (
		user_id TEXT PRIMARY KEY,
		provider_id TEXT NOT NULL,
		groups TEXT NOT NULL DEFAULT '[]',
		last_ok_at TEXT NOT NULL,
		valid_until TEXT NOT NULL,
		last_try_at TEXT NOT NULL DEFAULT '',
		refresh_enc TEXT NOT NULL DEFAULT ''
	);
	CREATE UNIQUE INDEX users_identity ON users(provider, external_id) WHERE provider <> 'local';`,

	// 7: the provider ended an identity (invalid_grant, left the guild): it does not count as able to log in
	// until the person logs in again.
	`ALTER TABLE identities ADD COLUMN refused INTEGER NOT NULL DEFAULT 0;`,

	// 8: a provider account that ever held a grant (users.ever_granted) is never taken for one that waited and
	// never got access. Backfill errs on the side of keeping: every provider account with a direct binding or
	// with stored groups counts as granted (whether those groups matched a binding then is not known).
	`ALTER TABLE users ADD COLUMN ever_granted INTEGER NOT NULL DEFAULT 0;
	UPDATE users SET ever_granted=1 WHERE provider<>'local' AND (
		EXISTS (SELECT 1 FROM bindings b WHERE b.subject='user:'||users.id)
		OR EXISTS (SELECT 1 FROM identities i WHERE i.user_id=users.id AND i.groups NOT IN ('[]','','null')));`,
	// 9: two-factor login and API tokens. totp: the secret is encrypted (internal/secretbox, key file
	// mfa-secret-key), last_step is the newest time step accepted (replay protection); recovery codes are stored as
	// keyed hashes; a passkey is the JSON of its credential (public key, sign counter). Sessions get a stage ("full" or
	// "enrol": a login that must still enrol a second factor), the time of the last strong check, a random id for the
	// session list and the way they were opened. API tokens keep only the hash of the secret.
	`CREATE TABLE totp (
		user_id TEXT PRIMARY KEY,
		secret_enc TEXT NOT NULL,
		confirmed INTEGER NOT NULL DEFAULT 0,
		last_step INTEGER NOT NULL DEFAULT 0,
		created_at TEXT NOT NULL
	);
	CREATE TABLE recovery_codes (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		user_id TEXT NOT NULL,
		code_hash TEXT NOT NULL,
		created_at TEXT NOT NULL,
		used_at TEXT
	);
	CREATE INDEX recovery_codes_user ON recovery_codes(user_id);
	CREATE TABLE passkeys (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		user_id TEXT NOT NULL,
		name TEXT NOT NULL,
		credential_id TEXT NOT NULL UNIQUE,
		credential TEXT NOT NULL,
		created_at TEXT NOT NULL,
		last_used_at TEXT NOT NULL DEFAULT ''
	);
	CREATE INDEX passkeys_user ON passkeys(user_id);
	CREATE TABLE api_tokens (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL,
		owner_id TEXT NOT NULL DEFAULT '',
		created_by TEXT NOT NULL DEFAULT '',
		token_hash TEXT NOT NULL UNIQUE,
		created_at TEXT NOT NULL,
		expires_at TEXT NOT NULL,
		revoked_at TEXT,
		last_used_at TEXT NOT NULL DEFAULT ''
	);
	CREATE INDEX api_tokens_owner ON api_tokens(owner_id);
	ALTER TABLE auth_sessions ADD COLUMN stage TEXT NOT NULL DEFAULT 'full';
	ALTER TABLE auth_sessions ADD COLUMN fresh_at TEXT NOT NULL DEFAULT '';
	ALTER TABLE auth_sessions ADD COLUMN sid TEXT NOT NULL DEFAULT '';
	ALTER TABLE auth_sessions ADD COLUMN method TEXT NOT NULL DEFAULT 'password';
	UPDATE auth_sessions SET sid=lower(hex(randomblob(8)));
	ALTER TABLE users ADD COLUMN passkey_login INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE roles ADD COLUMN require_two_factor INTEGER NOT NULL DEFAULT 0;`,
	// 10: when a session last passed an explicit check (a second factor, the password or the provider again), apart
	// from fresh_at, which the login itself also sets
	`ALTER TABLE auth_sessions ADD COLUMN reauth_at TEXT NOT NULL DEFAULT '';`,
	// 11: who owns an object, the UI ('') or the config file ('config'); tags_managed: the config file owns the
	// tags of this server
	`ALTER TABLE roles ADD COLUMN managed_by TEXT NOT NULL DEFAULT '';
	ALTER TABLE bindings ADD COLUMN managed_by TEXT NOT NULL DEFAULT '';
	ALTER TABLE providers ADD COLUMN managed_by TEXT NOT NULL DEFAULT '';
	ALTER TABLE servers ADD COLUMN tags_managed INTEGER NOT NULL DEFAULT 0;`,
	// 12: the daily retention purge selects finished sessions by when they ended
	`CREATE INDEX player_sessions_left ON player_sessions(left_at) WHERE left_at IS NOT NULL;`,
}

// laterMigrations are the migrations after 12: each has a text for both databases (the PostgreSQL baseline equals
// SQLite's schema at version 12, so the first twelve have no PostgreSQL text).
var laterMigrations = []struct{ sqlite, postgres string }{
	// 13: chat moderation (internal/chatmod): checks with the messages people review, the keys of their authors (for
	// deletion at the service), one random source name per server, and the deletions that still have to reach the service
	{sqlite: `CREATE TABLE chat_checks (
		id TEXT PRIMARY KEY,
		server_id TEXT NOT NULL,
		ts TEXT NOT NULL,
		channel TEXT NOT NULL,
		state TEXT NOT NULL,
		request TEXT NOT NULL DEFAULT '',
		messages TEXT NOT NULL DEFAULT '[]',
		first_try_at TEXT NOT NULL DEFAULT '',
		scored_at TEXT NOT NULL DEFAULT '',
		review TEXT NOT NULL DEFAULT '',
		expires_at TEXT NOT NULL DEFAULT '',
		language TEXT NOT NULL DEFAULT '',
		scores TEXT NOT NULL DEFAULT '',
		model TEXT NOT NULL DEFAULT '',
		verdict TEXT NOT NULL DEFAULT '',
		verdict_by TEXT NOT NULL DEFAULT '',
		verdict_at TEXT NOT NULL DEFAULT '',
		verdict_state TEXT NOT NULL DEFAULT ''
	);
	CREATE INDEX chat_checks_state ON chat_checks(state, ts);
	CREATE INDEX chat_checks_server ON chat_checks(server_id, ts);
	CREATE TABLE chat_check_authors (
		check_id TEXT NOT NULL,
		author INTEGER NOT NULL,
		author_key TEXT NOT NULL,
		PRIMARY KEY (check_id, author, author_key)
	);
	CREATE INDEX chat_check_authors_key ON chat_check_authors(author_key);
	CREATE TABLE chat_sources (
		server_id TEXT PRIMARY KEY,
		source TEXT NOT NULL
	);
	CREATE TABLE chat_deletions (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		kind TEXT NOT NULL,
		payload TEXT NOT NULL,
		created_at TEXT NOT NULL,
		done_at TEXT NOT NULL DEFAULT '',
		refused TEXT NOT NULL DEFAULT '',
		deleted INTEGER NOT NULL DEFAULT 0
	);
	CREATE INDEX chat_deletions_open ON chat_deletions(done_at);`,
		postgres: `CREATE TABLE chat_checks (
		id TEXT COLLATE "C" PRIMARY KEY,
		server_id TEXT COLLATE "C" NOT NULL,
		ts TEXT COLLATE "C" NOT NULL,
		channel TEXT COLLATE "C" NOT NULL,
		state TEXT COLLATE "C" NOT NULL,
		request TEXT COLLATE "C" NOT NULL DEFAULT '',
		messages TEXT COLLATE "C" NOT NULL DEFAULT '[]',
		first_try_at TEXT COLLATE "C" NOT NULL DEFAULT '',
		scored_at TEXT COLLATE "C" NOT NULL DEFAULT '',
		review TEXT COLLATE "C" NOT NULL DEFAULT '',
		expires_at TEXT COLLATE "C" NOT NULL DEFAULT '',
		language TEXT COLLATE "C" NOT NULL DEFAULT '',
		scores TEXT COLLATE "C" NOT NULL DEFAULT '',
		model TEXT COLLATE "C" NOT NULL DEFAULT '',
		verdict TEXT COLLATE "C" NOT NULL DEFAULT '',
		verdict_by TEXT COLLATE "C" NOT NULL DEFAULT '',
		verdict_at TEXT COLLATE "C" NOT NULL DEFAULT '',
		verdict_state TEXT COLLATE "C" NOT NULL DEFAULT ''
	);
	CREATE INDEX chat_checks_state ON chat_checks(state, ts);
	CREATE INDEX chat_checks_server ON chat_checks(server_id, ts);
	CREATE TABLE chat_check_authors (
		check_id TEXT COLLATE "C" NOT NULL,
		author BIGINT NOT NULL,
		author_key TEXT COLLATE "C" NOT NULL,
		PRIMARY KEY (check_id, author, author_key)
	);
	CREATE INDEX chat_check_authors_key ON chat_check_authors(author_key);
	CREATE TABLE chat_sources (
		server_id TEXT COLLATE "C" PRIMARY KEY,
		source TEXT COLLATE "C" NOT NULL
	);
	CREATE TABLE chat_deletions (
		id BIGINT GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY,
		kind TEXT COLLATE "C" NOT NULL,
		payload TEXT COLLATE "C" NOT NULL,
		created_at TEXT COLLATE "C" NOT NULL,
		done_at TEXT COLLATE "C" NOT NULL DEFAULT '',
		refused TEXT COLLATE "C" NOT NULL DEFAULT '',
		deleted BIGINT NOT NULL DEFAULT 0
	);
	CREATE INDEX chat_deletions_open ON chat_deletions(done_at);`},
}

func migrationCount() int { return len(migrations) + len(laterMigrations) }

// sqliteMigration is migration i+1 for SQLite.
func sqliteMigration(i int) string {
	if i < len(migrations) {
		return migrations[i]
	}
	return laterMigrations[i-len(migrations)].sqlite
}

// Open opens (and creates) <dir>/panel.db and migrates it.
func Open(dir string) (*Store, error) { return OpenWrapped(dir, nil) }

// OpenWrapped is Open with the connector wrapped by wrap (tests: fault injection).
func OpenWrapped(dir string, wrap func(driver.Connector) driver.Connector) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return OpenFileWrapped(filepath.Join(dir, "panel.db"), wrap)
}

// OpenFile opens a database file; ":memory:"-like paths are not supported
// because the pool uses several connections.
func OpenFile(path string) (*Store, error) { return OpenFileWrapped(path, nil) }

// OpenFileWrapped is OpenFile with the connector wrapped by wrap (tests: fault injection).
func OpenFileWrapped(path string, wrap func(driver.Connector) driver.Connector) (*Store, error) {
	privateFiles(path)
	// _txlock=immediate: a transaction takes the writer lock when it begins (as on PostgreSQL, see pgdriver.go) and waits
	// for it up to busy_timeout. With SQLite's default, one that reads first and writes later fails at once with
	// SQLITE_BUSY when anything else wrote in between. A transaction that only reads says so (sql.TxOptions.ReadOnly).
	dsn := "file:" + path + "?_txlock=immediate&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(1)"
	probe, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	var c driver.Connector = dsnConnector{dsn: dsn, drv: probe.Driver()}
	if wrap != nil {
		c = wrap(c)
	}
	db := sql.OpenDB(c)
	db.SetMaxOpenConns(4)
	s := &Store{DB: db, path: path}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// dsnConnector connects through a registered driver by name, like sql.Open does.
type dsnConnector struct {
	dsn string
	drv driver.Driver
}

func (c dsnConnector) Connect(context.Context) (driver.Conn, error) { return c.drv.Open(c.dsn) }
func (c dsnConnector) Driver() driver.Driver                        { return c.drv }

func (s *Store) migrate() error {
	if s.pg != nil {
		return s.migratePG()
	}
	if _, err := s.DB.Exec(`CREATE TABLE IF NOT EXISTS schema_version (version INTEGER NOT NULL)`); err != nil {
		return err
	}
	var v int
	err := s.DB.QueryRow(`SELECT COALESCE(MAX(version),0) FROM schema_version`).Scan(&v)
	if err != nil {
		return err
	}
	if v > migrationCount() {
		return errNewer(v, migrationCount())
	}
	for i := v; i < migrationCount(); i++ {
		if i == 1 && v == 1 { // migration 2 is one-way (it deletes admin_password_hash)
			if err := s.backup(s.path + ".pre-rbac"); err != nil {
				return fmt.Errorf("backup before migration 2: %w", err)
			}
		}
		tx, err := s.DB.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(sqliteMigration(i)); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %d: %w", i+1, err)
		}
		if _, err := tx.Exec(`INSERT INTO schema_version(version) VALUES (?)`, i+1); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

// schemaTimeout bounds the creation or migration of the PostgreSQL schema.
const schemaTimeout = 10 * time.Minute

// migratePG brings a PostgreSQL database to the current version in one transaction (which holds the writer lock,
// so two commanders starting together cannot both migrate). A new database gets the baseline, which equals SQLite's
// schema at version 12; later migrations run their PostgreSQL text.
func (s *Store) migratePG() error {
	// schema creation is a long job: it brings a deadline of its own, longer than that of an ordinary statement
	ctx, cancel := context.WithTimeout(context.Background(), schemaTimeout)
	defer cancel()
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_version (version BIGINT NOT NULL)`); err != nil {
		return err
	}
	var v int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(version),0) FROM schema_version`).Scan(&v); err != nil {
		return err
	}
	if v == 0 {
		if _, err := tx.ExecContext(ctx, pgBaseline); err != nil {
			return fmt.Errorf("PostgreSQL baseline: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO schema_version(version) VALUES (?)`, pgBaselineVersion); err != nil {
			return err
		}
		v = pgBaselineVersion
	}
	if v < pgBaselineVersion {
		return fmt.Errorf("the database has schema version %d, older than the PostgreSQL baseline %d", v, pgBaselineVersion)
	}
	if v > migrationCount() {
		return errNewer(v, migrationCount())
	}
	for i := v; i < migrationCount(); i++ {
		text := laterMigrations[i-len(migrations)].postgres
		if text == "" {
			return fmt.Errorf("migration %d has no PostgreSQL text", i+1)
		}
		if _, err := tx.ExecContext(ctx, text); err != nil {
			return fmt.Errorf("migration %d: %w", i+1, err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO schema_version(version) VALUES (?)`, i+1); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// backup copies the database to dst (mode 0600) unless a copy exists already
// (it is kept and the log says so; an empty file is a crash between create
// and copy and is redone). It is a consistent copy made by SQLite (VACUUM
// INTO), not a file copy: the database is in WAL mode, a file copy could miss
// committed pages. A failure is logged and returned: the migration stops.
func (s *Store) backup(dst string) error {
	err := s.backupTo(dst)
	if err != nil {
		log.Printf("store: backup %s failed, the migration stops: %v", dst, err)
	}
	return err
}

func (s *Store) backupTo(dst string) error {
	f, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, os.ErrExist) {
		fi, serr := os.Stat(dst)
		if serr == nil && fi.Mode().IsRegular() && fi.Size() > 0 {
			log.Printf("store: keeping the existing backup %s (%d bytes, from %s); it is not overwritten", dst, fi.Size(), fi.ModTime().Format(time.RFC3339))
			return nil
		}
		if serr != nil || !fi.Mode().IsRegular() {
			return fmt.Errorf("%s exists and is not a file", dst)
		}
		f, err = os.OpenFile(dst, os.O_WRONLY, 0o600) // empty leftover: redo it
	}
	if err != nil {
		return err
	}
	f.Close()
	if _, err := s.DB.Exec(`VACUUM INTO ?`, dst); err != nil {
		os.Remove(dst)
		return err
	}
	return os.Chmod(dst, 0o600)
}

// Close closes the database.
func (s *Store) Close() error {
	if s.pg != nil {
		s.pg.release()
	}
	err := s.DB.Close()
	if s.unlock != nil {
		s.unlock()
		s.unlock = nil
	}
	return err
}

// Setting returns a stored setting ("" if unset, and also "" if the database did not answer): only for values that
// are shown or have a harmless default. A value that decides something (a lock, a mode, a key) is read with
// SettingErr.
func (s *Store) Setting(key string) string {
	var v string
	_ = s.DB.QueryRow(`SELECT value FROM settings WHERE key=?`, key).Scan(&v)
	return v
}

// SetSetting stores a setting.
func (s *Store) SetSetting(key, value string) error {
	_, err := s.DB.Exec(`INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
	return err
}

// Time formats a time the way all tables store it.
func Time(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// ParseTime parses a stored time; zero time on failure.
func ParseTime(s string) time.Time {
	t, _ := time.Parse(time.RFC3339, s)
	return t
}
