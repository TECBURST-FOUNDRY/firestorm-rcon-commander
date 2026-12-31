// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"net"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
	"modernc.org/sqlite"
)

// Every query of this program is one text that runs on SQLite and on PostgreSQL. What cannot be one text is here,
// one helper per construct; callers never branch on the database.

// JSONEach is the table expression over the values of the JSON array in expr (a column or one "?"): rows with
// one column, "value". Use it where SQLite has json_each:
//
//	`... server_id IN (SELECT value FROM ` + st.JSONEach(`?`) + `)`
func (s *Store) JSONEach(expr string) string {
	if s.pg != nil {
		return "rcon_json_values(" + expr + ")"
	}
	return "json_each(" + expr + ")"
}

// AmongEach is the condition that expr is one of the values of the JSON array in one "?"; value is what is compared, an
// expression over the column "value" (`value`, `lower(value)`). Use it instead of IN with JSONEach where expr has to be
// found through an index: PostgreSQL takes a table function for 1000 rows that match half of the table, and reads the
// whole table then. An array counts as a few values.
func (s *Store) AmongEach(expr, value string) string {
	list := "(SELECT " + value + " FROM " + s.JSONEach("?") + ")"
	if s.pg != nil {
		return expr + " = ANY(ARRAY" + list + ")"
	}
	return expr + " IN " + list
}

// BeyondASCII is the condition that the text expr holds a character that is not visible ASCII (space to ~): a letter
// outside ASCII or a control character.
func (s *Store) BeyondASCII(expr string) string {
	if s.pg != nil {
		return "(" + expr + ") ~ '[^ -~]'"
	}
	return "(" + expr + ") GLOB '*[^ -~]*'"
}

// queryRower is a database or a transaction.
type queryRower interface {
	QueryRow(query string, args ...any) *sql.Row
}

// InsertID inserts a row and returns its generated id (a statement without RETURNING; INSERT ... RETURNING id is
// on both databases, LastInsertId is on SQLite only).
func InsertID(x queryRower, insert string, args ...any) (int64, error) {
	var id int64
	err := x.QueryRow(insert+` RETURNING id`, args...).Scan(&id)
	return id, err
}

// IsUnique reports whether err is a violated unique constraint or primary key (a name that is taken).
func IsUnique(err error) bool {
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		return pe.Code == "23505"
	}
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed")
}

// IsDataError reports whether err says that the data itself is refused, so that writing it again can never work:
// a value that cannot be stored or is too big (PostgreSQL SQLSTATE class 22), a violated constraint (class 23), a
// value too long for an index (class 54, program limit exceeded), on SQLite a constraint, a type mismatch or a value that is too big. Everything else (a full or read-only database, a
// failover, a deadlock, a lost connection) is not the data's fault: what could not be written then is kept.
func IsDataError(err error) bool {
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		return strings.HasPrefix(pe.Code, "22") || strings.HasPrefix(pe.Code, "23") || strings.HasPrefix(pe.Code, "54")
	}
	var se *sqlite.Error
	if errors.As(err, &se) {
		switch se.Code() & 0xff { // the primary result code
		case 18, 19, 20: // SQLITE_TOOBIG, SQLITE_CONSTRAINT, SQLITE_MISMATCH
			return true
		}
	}
	return false
}

// Unavailable reports whether err is the database not answering (a lost connection, a timeout, a server that is
// down or full, a lock wait that ended) as against a statement that is wrong or a row that is not there. The API
// answers 503 for it. A closed store counts: nothing can be read from it.
func Unavailable(err error) bool {
	if err == nil {
		return false
	}
	var pe *pgconn.PgError
	var ne net.Error
	switch {
	case errors.Is(err, ErrUnavailable), errors.Is(err, sql.ErrConnDone), errors.Is(err, driver.ErrBadConn), errors.Is(err, context.DeadlineExceeded):
		return true
	case errors.As(err, &pe):
		// connection exceptions (08), resource limits (53), operator intervention (57), a lock wait that ended (55P03)
		return strings.HasPrefix(pe.Code, "08") || strings.HasPrefix(pe.Code, "53") || strings.HasPrefix(pe.Code, "57") || pe.Code == "55P03"
	case errors.As(err, &ne):
		return true
	}
	m := err.Error()
	return strings.Contains(m, "database is closed") || strings.Contains(m, "SQLITE_BUSY") || strings.Contains(m, "database is locked") ||
		strings.Contains(m, "conn closed") || strings.Contains(m, "unexpected EOF") || strings.Contains(m, "broken pipe") || strings.Contains(m, "connection reset")
}

// SettingErr is Setting that tells a missing key (found false) from a database that did not answer (err): use it
// wherever the value decides something, so a failure never reads as "not set".
func (s *Store) SettingErr(key string) (value string, found bool, err error) {
	switch err := s.DB.QueryRow(`SELECT value FROM settings WHERE key=?`, key).Scan(&value); {
	case err == nil:
		return value, true, nil
	case errors.Is(err, sql.ErrNoRows):
		return "", false, nil
	default:
		return "", false, err
	}
}

// OldestFirst is an ORDER BY list that puts the oldest row of a table first: by its creation time, and rows of
// the same second in insertion order. SQLite has that order in rowid; PostgreSQL has none, so rows of one second
// are told apart by id (a stable choice, not insertion order: a design limit, see docs/database.md).
func (s *Store) OldestFirst(createdAt, idCol string) string {
	if s.pg != nil {
		return createdAt + ", " + idCol
	}
	return createdAt + ", rowid"
}
