// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/keyfile"
)

// ErrTargetNotEmpty is returned when the target database already holds users or servers: a copy never merges.
var ErrTargetNotEmpty = errors.New("the PostgreSQL database already holds users or servers: a copy goes into an empty database only")

// TableCount is the row count of a table in the source and in the target after a copy.
type TableCount struct {
	Table      string
	Source, To int64
	// Cleaned counts the text values that were changed on the way (CleanText: NUL removed, invalid UTF-8 replaced),
	// because PostgreSQL cannot store them.
	Cleaned int64
}

// CopyOptions are the key files of the source install: the copy stores their check values with the data, so the
// key guard of the target knows the keys from the first start on.
type CopyOptions struct {
	// KeyDir is the data directory of the source; Keys describes the key files in it (by file name).
	KeyDir string
	Keys   map[string]KeyInfo
}

// copyTimeout bounds a copy: a long job brings its own deadline (statements without one get a short one).
const copyTimeout = time.Hour

// lister is a database or a transaction.
type lister interface {
	Query(query string, args ...any) (*sql.Rows, error)
	QueryRow(query string, args ...any) *sql.Row
}

// dataTables lists the tables of a SQLite database from its own schema, so a table added by a later migration is
// copied without anyone remembering it. schema_version belongs to each database and is not copied.
func dataTables(db lister) ([]string, error) {
	rows, err := db.Query(`SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' AND name <> 'schema_version' ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// DataTables is the list of tables a copy moves (tests compare it with the PostgreSQL schema).
func (s *Store) DataTables() ([]string, error) {
	if s.pg != nil {
		rows, err := s.DB.Query(`SELECT table_name FROM information_schema.tables WHERE table_schema = current_schema() AND table_type='BASE TABLE' AND table_name <> 'schema_version' ORDER BY table_name`)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var n string
			if err := rows.Scan(&n); err != nil {
				return nil, err
			}
			out = append(out, n)
		}
		return out, rows.Err()
	}
	return dataTables(s.DB)
}

func columnsOf(db lister, table string) ([]string, error) {
	rows, err := db.Query(`SELECT name FROM pragma_table_info(?) ORDER BY cid`, table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// copyKeyChecks reads the key files of the source install (never makes one) and returns their check values. A key
// file that is missing while the source holds values sealed with it is an error: the target would remember a key
// that is not the one, and the values could never be read.
func copyKeyChecks(src lister, o CopyOptions) (map[string]string, error) {
	names := make([]string, 0, len(o.Keys))
	for n := range o.Keys {
		names = append(names, n)
	}
	sort.Strings(names)
	checks := map[string]string{}
	for _, n := range names {
		path := filepath.Join(o.KeyDir, n)
		b, err := os.ReadFile(path)
		switch {
		case err == nil:
			if len(b) < keyfile.Size {
				return nil, fmt.Errorf("copy: the key file %s is %d bytes, want %d: restore it from a backup", path, len(b), keyfile.Size)
			}
			checks[n] = KeyCheck(b[:keyfile.Size])
		case errors.Is(err, fs.ErrNotExist):
			sealed, serr := hasSealed(src, o.Keys[n])
			if serr != nil {
				return nil, serr
			}
			if sealed {
				return nil, fmt.Errorf("copy: the key file %s is missing from %s, but the database holds values sealed with it: restore the file from your backup into that directory, then copy again. Nothing was written. Without it: %s", n, o.KeyDir, o.Keys[n].Lost)
			}
		default:
			return nil, fmt.Errorf("copy: key file %s: %w", path, err)
		}
	}
	return checks, nil
}

// CopyTo copies every table of the SQLite database s into the empty PostgreSQL database dst, in one transaction,
// sets the identity sequences and compares the row counts of both sides (an error when any differ). The source is
// read in one transaction too, so a commander that still runs on it gives a consistent copy, not a mixed one. It
// refuses a target that holds a user or a server, and a source that is not SQLite. The source is only read.
// Text PostgreSQL cannot store is cleaned (TableCount.Cleaned); the check values of the key files in o go in
// with the data.
func (s *Store) CopyTo(ctx context.Context, dst *Store, o CopyOptions) ([]TableCount, error) {
	if s.pg != nil || dst.pg == nil {
		return nil, errors.New("copy: the source must be SQLite and the target PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(ctx, copyTimeout)
	defer cancel()
	var n int
	if err := dst.DB.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM users) + (SELECT COUNT(*) FROM servers)`).Scan(&n); err != nil {
		return nil, err
	}
	if n > 0 {
		return nil, ErrTargetNotEmpty
	}
	src, err := s.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true}) // one snapshot of the source; no lock, so a commander that runs on it goes on writing
	if err != nil {
		return nil, err
	}
	defer src.Rollback()
	tables, err := dataTables(src)
	if err != nil {
		return nil, err
	}
	known, err := dst.DataTables()
	if err != nil {
		return nil, err
	}
	if strings.Join(tables, ",") != strings.Join(known, ",") {
		return nil, fmt.Errorf("copy: the tables of the two databases differ (SQLite %v, PostgreSQL %v)", tables, known)
	}
	checks, err := copyKeyChecks(src, o)
	if err != nil {
		return nil, err
	}
	tx, err := dst.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	// the target is new: the settings its own start wrote (key check values of an earlier try) must not stay in the way
	if _, err := tx.ExecContext(ctx, `DELETE FROM settings`); err != nil {
		return nil, err
	}
	var counts []TableCount
	for _, t := range tables {
		cols, err := columnsOf(src, t)
		if err != nil {
			return nil, err
		}
		ins := `INSERT INTO ` + t + `(` + strings.Join(cols, ",") + `) VALUES(` + strings.TrimSuffix(strings.Repeat("?,", len(cols)), ",") + `)`
		rows, err := src.QueryContext(ctx, `SELECT `+strings.Join(cols, ",")+` FROM `+t)
		if err != nil {
			return nil, err
		}
		var copied, cleaned int64
		for rows.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				rows.Close()
				return nil, err
			}
			for i, v := range vals { // SQLite hands text back as bytes in some cases; PostgreSQL text takes a string
				if b, ok := v.([]byte); ok {
					v = string(b)
				}
				if str, ok := v.(string); ok {
					c := CleanText(str)
					if c != str {
						cleaned++
					}
					v = c
				}
				vals[i] = v
			}
			if _, err := tx.ExecContext(ctx, ins, vals...); err != nil {
				rows.Close()
				return nil, fmt.Errorf("copy %s: %w", t, err)
			}
			copied++
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
		var cnt, to int64
		if err := src.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+t).Scan(&cnt); err != nil {
			return nil, err
		}
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+t).Scan(&to); err != nil {
			return nil, err
		}
		counts = append(counts, TableCount{Table: t, Source: cnt, To: to, Cleaned: cleaned})
		if cnt != to || copied != cnt {
			return counts, fmt.Errorf("copy %s: %d rows in SQLite, %d in PostgreSQL after the copy: nothing was written", t, cnt, to)
		}
		// the ids the rows brought: the next one the database makes must come after them, and after every id SQLite
		// ever gave (AUTOINCREMENT remembers deleted ones in sqlite_sequence), so an old id is never given twice
		var identity bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = ? AND column_name = 'id' AND is_identity = 'YES')`, t).Scan(&identity); err != nil {
			return nil, err
		}
		if identity {
			var last int64
			if err := src.QueryRowContext(ctx, `SELECT COALESCE((SELECT seq FROM sqlite_sequence WHERE name=?), 0)`, t).Scan(&last); err != nil {
				return nil, err
			}
			if _, err := tx.ExecContext(ctx, `SELECT setval(CAST(pg_get_serial_sequence(?, 'id') AS regclass), GREATEST(CAST(? AS BIGINT), COALESCE((SELECT MAX(id) FROM `+t+`), 0), 1), GREATEST(CAST(? AS BIGINT), COALESCE((SELECT MAX(id) FROM `+t+`), 0)) > 0)`, t, last, last); err != nil {
				return nil, fmt.Errorf("sequence of %s: %w", t, err)
			}
		}
	}
	// the check values of the key files, with the data in the same transaction: a copy that committed without them
	// would let the first start of the target accept any new key
	for name, check := range checks {
		if _, err := tx.ExecContext(ctx, `INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, keyCheckSetting(name), check); err != nil {
			return nil, fmt.Errorf("copy: store the check value of %s: %w", name, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	sort.Slice(counts, func(i, j int) bool { return counts[i].Table < counts[j].Table })
	return counts, nil
}
