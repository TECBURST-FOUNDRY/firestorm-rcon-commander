// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"os"
	"time"
)

// oldPasswords is the settings key that says that the database files may still hold clear RCON passwords in places no
// query sees (free space, the write-ahead log). Migration 14 sets it in a database that was in use, EraseOldPasswords removes it when it is done.
const oldPasswords = "erase-clear-passwords"

// eraseTimeout bounds the clean-up as a whole: it runs in the start, and a cluster kills a commander that does not
// answer within about a minute. checkpointTime of it is kept for the write-ahead log when VACUUM takes too long.
const (
	eraseTimeout   = 20 * time.Second
	checkpointTime = 5 * time.Second
)

// eraseInMemory is the size of a SQLite file up to which VACUUM keeps its copy in memory. A larger one goes to the
// folder for temporary files, in our container image (read-only root) the data folder: a container has little memory.
const eraseInMemory = 64 << 20

// MarkOldPasswords records, in the transaction that sealed clear passwords, that the files have to be cleaned.
func MarkOldPasswords(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO settings(key,value) VALUES(?,'pending') ON CONFLICT(key) DO NOTHING`, oldPasswords)
	return err
}

// EraseOldPasswords rewrites the files so that they no longer hold the clear RCON passwords an older version stored,
// also those of servers that were changed or deleted. It runs once, after the passwords were sealed. A failure is
// logged and tried again at the next start: it must not keep the commander from starting.
func (s *Store) EraseOldPasswords(ctx context.Context) {
	_, pending, err := s.SettingErr(oldPasswords)
	if err == nil && pending {
		if err = s.eraseFree(ctx); err == nil {
			_, err = s.DB.ExecContext(ctx, `DELETE FROM settings WHERE key=?`, oldPasswords)
		}
	}
	if err != nil {
		log.Printf("store: the RCON passwords are sealed, but old clear ones may still be in the free space of the database files; the next start tries again, or clean them by hand (docs/database.md, \"RCON passwords\"): %v", err)
	}
}

func (s *Store) eraseFree(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, eraseTimeout)
	defer cancel()
	if s.pg != nil {
		// FULL: a plain VACUUM leaves the bytes of the old rows in the page. ANALYZE: the statistics of the table hold
		// sample values of the column (pg_stats). Rows that a transaction older than the sealing can still see are
		// kept, and nothing says so reliably (the snapshots of other roles are hidden from us): docs/database.md.
		_, err := s.DB.ExecContext(ctx, `VACUUM (FULL, ANALYZE) servers`)
		return err
	}
	vctx, vcancel := context.WithTimeout(ctx, eraseTimeout-checkpointTime)
	verr := s.vacuum(vctx)
	vcancel()
	// also after a failed VACUUM: the log holds the pages as they were before the passwords were sealed
	var busy, frames, done int
	cerr := s.DB.QueryRowContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &frames, &done)
	if cerr == nil && busy != 0 {
		cerr = errors.New("another program uses the database: its write-ahead log could not be emptied")
	}
	return errors.Join(verr, cerr)
}

// vacuum rewrites the SQLite file without its free space.
func (s *Store) vacuum(ctx context.Context) error {
	fi, err := os.Stat(s.path)
	if err != nil {
		return err
	}
	conn, err := s.DB.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if fi.Size() <= eraseInMemory {
		if _, err := conn.ExecContext(ctx, `PRAGMA temp_store=MEMORY`); err != nil {
			return err
		}
		defer func() { _, _ = conn.ExecContext(context.WithoutCancel(ctx), `PRAGMA temp_store=DEFAULT`) }()
	}
	if _, err := conn.ExecContext(ctx, `VACUUM`); err != nil {
		return fmt.Errorf("VACUUM: %w", err)
	}
	return nil
}
